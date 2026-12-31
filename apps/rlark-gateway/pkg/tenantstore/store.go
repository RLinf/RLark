package tenantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// idInsertRetries bounds how many times a generated business ID is regenerated
// after a primary-key conflict before the operation fails.
const idInsertRetries = 3

// usageBindingIDPrefix prefixes resource usage binding identifiers.
const usageBindingIDPrefix = "rub-"

// TenancyStore is the PostgreSQL implementation of the tenant storage entry
// points: tenant.TenantStore, tenant.MembershipStore, tenant.PreferenceStore,
// and tenant.UsageBindingStore. Invariants (optimistic locking, the last-owner
// guard, exclusive-binding uniqueness) are enforced inside single database
// transactions and surface as the sentinel errors from pkg/tenant; driver
// errors stay in the chain via %w.
type TenancyStore struct {
	db        bun.IDB
	workloads WorkloadCounter
}

// Interface conformance.
var (
	_ tenant.TenantStore       = (*TenancyStore)(nil)
	_ tenant.MembershipStore   = (*TenancyStore)(nil)
	_ tenant.PreferenceStore   = (*TenancyStore)(nil)
	_ tenant.UsageBindingStore = (*TenancyStore)(nil)
)

// NewTenancyStore creates a TenancyStore on top of an open bun handle.
func NewTenancyStore(db bun.IDB) *TenancyStore {
	return &TenancyStore{db: db}
}

// isUniqueViolation reports whether err is a PostgreSQL unique-constraint
// violation (SQLSTATE 23505), optionally on the named constraint.
func isUniqueViolation(err error, constraint string) bool {
	var pgErr pgdriver.Error
	if !errors.As(err, &pgErr) {
		return false
	}
	if pgErr.Field('C') != "23505" {
		return false
	}
	return constraint == "" || pgErr.Field('n') == constraint
}

// --- model conversion -------------------------------------------------------

func tenantToModel(t tenant.Tenant) (*TenantModel, error) {
	settings := t.Settings
	if settings == nil {
		settings = tenant.Settings{}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("marshal tenant settings: %w", err)
	}
	return &TenantModel{
		ID:           t.ID,
		DisplayName:  t.DisplayName,
		Description:  t.Description,
		Status:       string(t.Status),
		StatusReason: t.StatusReason,
		Settings:     raw,
		CreatedBy:    t.CreatedBy,
		ParentID:     t.ParentID,
		CreatedAt:    t.CreatedAt,
		UpdatedAt:    t.UpdatedAt,
		Revision:     t.Revision,
	}, nil
}

func tenantFromModel(m *TenantModel) (*tenant.Tenant, error) {
	settings := tenant.Settings{}
	if len(m.Settings) > 0 {
		if err := json.Unmarshal(m.Settings, &settings); err != nil {
			return nil, fmt.Errorf("unmarshal settings of tenant %s: %w", m.ID, err)
		}
	}
	namespace, err := coretenant.WorkloadNamespace(m.ID)
	if err != nil {
		return nil, err
	}
	return &tenant.Tenant{
		DefaultNamespace: namespace,
		OwnerUsername:    m.OwnerUsername,
		Conditions:       m.DomainConditions,
		ID:               m.ID,
		DisplayName:      m.DisplayName,
		Description:      m.Description,
		Status:           tenant.Status(m.Status),
		StatusReason:     m.StatusReason,
		Settings:         settings,
		CreatedBy:        m.CreatedBy,
		ParentID:         m.ParentID,
		CreatedAt:        m.CreatedAt,
		UpdatedAt:        m.UpdatedAt,
		Revision:         m.Revision,
	}, nil
}

func membershipFromModel(m *TenantMembershipModel) tenant.Membership {
	return tenant.Membership{
		RoleEligible: m.RoleEligible,
		Username:     m.Username,
		ID:           m.ID,
		TenantID:     m.TenantID,
		SubjectID:    m.SubjectID,
		SubjectType:  tenant.SubjectType(m.SubjectType),
		Roles:        slices.Clone(m.Roles),
		Status:       tenant.MembershipStatus(m.Status),
		JoinedAt:     m.JoinedAt,
		CreatedAt:    m.CreatedAt,
		UpdatedAt:    m.UpdatedAt,
		Revision:     m.Revision,
	}
}

func bindingFromModel(m *ResourceUsageBindingModel) tenant.UsageBinding {
	return tenant.UsageBinding{
		ID:                m.ID,
		ResourceKind:      m.ResourceKind,
		ResourceName:      m.ResourceName,
		TenantID:          m.TenantID,
		BindingType:       tenant.BindingType(m.BindingType),
		AllowedOperations: slices.Clone(m.AllowedOperations),
		ExpiresAt:         m.ExpiresAt,
		CreatedBy:         m.CreatedBy,
		CreatedAt:         m.CreatedAt,
	}
}

// recordEvent appends an audit record in the surrounding transaction.
func recordEvent(ctx context.Context, tx bun.IDB, tenantID, eventType, actor string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal tenant event payload: %w", err)
	}
	event := &TenantEventModel{
		TenantID:   tenantID,
		Type:       eventType,
		Actor:      actor,
		Payload:    raw,
		OccurredAt: time.Now().UTC(),
	}
	if _, err := tx.NewInsert().Model(event).Exec(ctx); err != nil {
		return fmt.Errorf("record tenant event %s: %w", eventType, err)
	}
	return nil
}

// --- TenantStore ------------------------------------------------------------

// CreateTenant persists a new tenant and its first Owner membership in one
// transaction. The tenant ID is always generated server-side; a primary-key
// conflict regenerates the ID and retries a bounded number of times.
func (s *TenancyStore) CreateTenant(ctx context.Context, t tenant.Tenant, owner string) (*tenant.Tenant, error) {
	return s.createTenant(ctx, t, owner, "", nil)
}

// CreateTenantWithAccount commits the new local account, initial credential,
// tenant and Owner membership as one unit. Existing accounts are never reset.
func (s *TenancyStore) CreateTenantWithAccount(ctx context.Context, t tenant.Tenant, username, hash string) (*tenant.Tenant, error) {
	id := tenant.NewID(tenant.UserIDPrefix)
	return s.createTenant(ctx, t, id, username, func(ctx context.Context, tx bun.Tx, tenantID string, now time.Time) error {
		return insertLocalAccount(ctx, tx, id, username, hash, tenantID, now)
	})
}

// reserveDisplayName serializes writers choosing the same normalized name. Legacy
// tenants can keep duplicate names until an operator renames them by stable ID.
func reserveDisplayName(ctx context.Context, tx bun.Tx, name, excludeID string) error {
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended(lower(?), 0))", name); err != nil {
		return fmt.Errorf("lock tenant name: %w", err)
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM tenants WHERE lower(display_name)=lower(?) AND id<>? AND deleted_at IS NULL)", name, excludeID).Scan(&exists); err != nil {
		return fmt.Errorf("check tenant name: %w", err)
	}
	if exists {
		return tenant.ErrTenantNameTaken
	}
	return nil
}

func insertLocalAccount(ctx context.Context, tx bun.Tx, id, username, hash, loginTenantID string, now time.Time) error {
	if err := tenant.ValidateDisplayName(username); err != nil {
		return fmt.Errorf("%w: invalid account name", tenant.ErrInvalidArgument)
	}
	if username == "admin" {
		return tenant.ErrUsernameTaken
	}
	user := UserModel{ID: id, LoginTenantID: loginTenantID, Username: username, DisplayName: username, PlatformRole: "user", Status: "Active", CreatedAt: now, UpdatedAt: now}
	// The bare login belongs to the built-in member, even if its directory row is missing.
	if username == "user" {
		user.Username = tenant.NewID("account_")
	}
	// Prefer the requested name in the global directory. A collision there
	// gets a distinct directory name; the membership keeps the requested alias.
	for attempt := 0; attempt < idInsertRetries; attempt++ {
		result, err := tx.NewInsert().Model(&user).On("CONFLICT (username) DO NOTHING").Exec(ctx)
		if err != nil {
			return fmt.Errorf("insert local user: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 1 {
			credential := UserCredentialModel{SubjectID: id, PasswordHash: hash, UpdatedAt: now}
			_, err := tx.NewInsert().Model(&credential).Exec(ctx)
			return err
		}
		user.Username = tenant.NewID("account_")
	}
	return fmt.Errorf("%w: could not allocate a unique directory username", tenant.ErrConflict)
}

func (s *TenancyStore) createTenant(ctx context.Context, t tenant.Tenant, owner, memberName string, provision func(context.Context, bun.Tx, string, time.Time) error) (*tenant.Tenant, error) {
	if err := tenant.ValidateDisplayName(t.DisplayName); err != nil {
		return nil, err
	}
	if err := tenant.ValidateDescription(t.Description); err != nil {
		return nil, err
	}
	if err := t.Settings.Validate(); err != nil {
		return nil, err
	}
	if owner == "" {
		return nil, fmt.Errorf("%w: owner subject is required", tenant.ErrInvalidArgument)
	}

	var lastErr error
	for attempt := 0; attempt < idInsertRetries; attempt++ {
		now := time.Now().UTC()
		t.ID = tenant.NewID(tenant.TenantIDPrefix)
		namespace, err := coretenant.WorkloadNamespace(t.ID)
		if err != nil {
			return nil, err
		}
		t.DefaultNamespace = namespace
		t.Status = tenant.StatusActive
		t.StatusReason = ""
		t.CreatedAt = now
		t.UpdatedAt = now
		t.Revision = 1

		model, err := tenantToModel(t)
		if err != nil {
			return nil, err
		}
		err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if err := reserveDisplayName(ctx, tx, t.DisplayName, ""); err != nil {
				return err
			}
			if provision != nil {
				if err := provision(ctx, tx, t.ID, now); err != nil {
					return err
				}
			}
			if err := assertTenantSubject(ctx, tx, owner); err != nil {
				return err
			}
			if _, err := tx.NewInsert().Model(model).Exec(ctx); err != nil {
				return fmt.Errorf("insert tenant: %w", err)
			}
			membership := &TenantMembershipModel{
				Username:    memberName,
				TenantID:    t.ID,
				SubjectID:   owner,
				SubjectType: string(tenant.SubjectTypeUser),
				Roles:       []string{tenant.RoleTenantOwner},
				Status:      string(tenant.MembershipStatusActive),
				JoinedAt:    &now,
				CreatedAt:   now,
				UpdatedAt:   now,
				Revision:    1,
			}
			if err := insertMembershipWithRetry(ctx, tx, membership); err != nil {
				return fmt.Errorf("insert first owner membership: %w", err)
			}
			return recordEvent(ctx, tx, t.ID, "TenantCreated", owner, map[string]string{"displayName": t.DisplayName})
		})
		if err == nil {
			result := t
			return &result, nil
		}
		if isUniqueViolation(err, "tenants_pkey") {
			lastErr = err
			continue
		}
		return nil, err
	}
	return nil, fmt.Errorf("%w: tenant ID generation conflicted %d times: %w", tenant.ErrConflict, idInsertRetries, lastErr)
}

// Scope every membership read, including counts that enforce a write invariant.
// Independent providers may supply subjects absent from the local directory.
const tenantMemberPredicate = `tm.subject_id <> '` + tenant.ReservedAdminUserID + `' AND NOT EXISTS (
    SELECT 1 FROM users operator WHERE operator.id = tm.subject_id AND operator.platform_role = '` + tenant.PlatformRoleAdmin + `')`

const ownerUsernameColumn = `(SELECT tm.username FROM tenant_memberships tm
    WHERE tm.tenant_id = tn.id AND tm.status = 'Active' AND 'TenantOwner' = ANY(tm.roles) AND ` + tenantMemberPredicate + `
    ORDER BY tm.created_at, tm.id LIMIT 1) AS owner_username`

// GetTenant returns the tenant or an error wrapping tenant.ErrNotFound.
func (s *TenancyStore) GetTenant(ctx context.Context, id string) (*tenant.Tenant, error) {
	model := new(TenantModel)
	err := s.db.NewSelect().Model(model).Column("tn.*").ColumnExpr(ownerUsernameColumn).Where("tn.id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: tenant %q", tenant.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get tenant %s: %w", id, err)
	}
	return tenantFromModel(model)
}

// ListTenants returns tenants matching the filter, ordered by creation time.
func (s *TenancyStore) ListTenants(ctx context.Context, opt tenant.ListTenantsOptions) ([]tenant.Tenant, error) {
	var models []TenantModel
	q := s.db.NewSelect().Model(&models).Column("tn.*").ColumnExpr(ownerUsernameColumn).Order("tn.created_at ASC", "tn.id ASC")
	if opt.Query != "" {
		q = q.Where("tn.display_name ILIKE ?", "%"+escapeLike(opt.Query)+"%")
	}
	if len(opt.Statuses) > 0 {
		statuses := make([]string, 0, len(opt.Statuses))
		for _, st := range opt.Statuses {
			statuses = append(statuses, string(st))
		}
		q = q.Where("tn.status IN (?)", bun.List(statuses))
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}
	result := make([]tenant.Tenant, 0, len(models))
	for i := range models {
		t, err := tenantFromModel(&models[i])
		if err != nil {
			return nil, err
		}
		result = append(result, *t)
	}
	return result, nil
}

// escapeLike escapes the LIKE wildcard characters in a user-supplied query.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// lockTenant loads the tenant row FOR UPDATE inside tx, serializing all
// mutations of the tenant and its memberships.
func lockTenant(ctx context.Context, tx bun.Tx, id string) (*TenantModel, error) {
	model := new(TenantModel)
	err := tx.NewSelect().Model(model).Where("tn.id = ?", id).For("UPDATE").Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: tenant %q", tenant.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("lock tenant %s: %w", id, err)
	}
	return model, nil
}

// UpdateTenant applies mutate inside a read-modify-write transaction. A
// non-zero expect is an optimistic-locking precondition on Revision; mismatch
// returns an error wrapping tenant.ErrConflict. A successful update bumps the
// revision by one.
func (s *TenancyStore) UpdateTenant(ctx context.Context, id string, mutate func(*tenant.Tenant) error, expect int64) (*tenant.Tenant, error) {
	var result *tenant.Tenant
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		model, err := lockTenant(ctx, tx, id)
		if err != nil {
			return err
		}
		if expect != 0 && model.Revision != expect {
			return fmt.Errorf("%w: tenant %s revision is %d, expected %d", tenant.ErrConflict, id, model.Revision, expect)
		}
		current, err := tenantFromModel(model)
		if err != nil {
			return err
		}
		if err := mutate(current); err != nil {
			return err
		}
		if err := tenant.ValidateDisplayName(current.DisplayName); err != nil {
			return err
		}
		if current.Description != model.Description {
			if err := tenant.ValidateDescription(current.Description); err != nil {
				return err
			}
		}
		if err := current.Settings.Validate(); err != nil {
			return err
		}
		// Immutable fields: identity, lifecycle, and bookkeeping columns are
		// never writable through UpdateTenant.
		current.ID = model.ID
		current.Status = tenant.Status(model.Status)
		current.StatusReason = model.StatusReason
		current.CreatedBy = model.CreatedBy
		current.CreatedAt = model.CreatedAt
		current.Revision = model.Revision + 1
		current.UpdatedAt = time.Now().UTC()

		if current.DisplayName != model.DisplayName {
			if err := reserveDisplayName(ctx, tx, current.DisplayName, model.ID); err != nil {
				return err
			}
		}
		updated, err := tenantToModel(*current)
		if err != nil {
			return err
		}
		updated.SuspendedAt = model.SuspendedAt
		updated.DeletingAt = model.DeletingAt
		updated.DeletedAt = model.DeletedAt
		res, err := tx.NewUpdate().Model(updated).ExcludeColumn("domain_conditions").
			WherePK().
			Where("revision = ?", model.Revision).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("update tenant %s: %w", id, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("update tenant %s: %w", id, err)
		} else if n == 0 {
			// Unreachable while the row is locked, kept as a belt-and-braces
			// guard against lost updates.
			return fmt.Errorf("%w: tenant %s was modified concurrently", tenant.ErrConflict, id)
		}
		result = current
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// TransitionStatus moves the tenant to the target status only when the current
// status is both in from and legal per the domain transition table. The
// transition event is recorded in the same transaction.
func (s *TenancyStore) TransitionStatus(ctx context.Context, id string, from []tenant.Status, to tenant.Status, reason, actor string) (*tenant.Tenant, error) {
	return s.transitionStatus(ctx, id, from, to, reason, actor, "")
}

// SuspendTenant applies the workload policy only if the tenant can be suspended.
func (s *TenancyStore) SuspendTenant(ctx context.Context, id, policy, reason, actor string) (*tenant.Tenant, error) {
	if err := (tenant.Settings{"suspendPolicy": policy}).Validate(); err != nil {
		return nil, err
	}
	return s.transitionStatus(ctx, id, []tenant.Status{tenant.StatusActive}, tenant.StatusSuspended, reason, actor, policy)
}

func (s *TenancyStore) transitionStatus(ctx context.Context, id string, from []tenant.Status, to tenant.Status, reason, actor, suspendPolicy string) (*tenant.Tenant, error) {
	var result *tenant.Tenant
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		model, err := lockTenant(ctx, tx, id)
		if err != nil {
			return err
		}
		current := tenant.Status(model.Status)
		if len(from) > 0 && !slices.Contains(from, current) {
			return fmt.Errorf("%w: cannot transition tenant %s from %q to %q", tenant.ErrInvalidTransition, id, current, to)
		}
		if err := tenant.TransitionStatus(current, to); err != nil {
			return err
		}
		now := time.Now().UTC()
		model.Status = string(to)
		model.StatusReason = reason
		model.UpdatedAt = now
		model.Revision++
		switch to {
		case tenant.StatusSuspended:
			model.SuspendedAt = &now
		case tenant.StatusActive:
			model.SuspendedAt = nil
		case tenant.StatusDeleting:
			model.DeletingAt = &now
		case tenant.StatusDeleted:
			model.DeletedAt = &now
		}
		update := tx.NewUpdate().Model(model).WherePK()
		payload := map[string]string{"from": string(current), "to": string(to), "reason": reason}
		if suspendPolicy != "" {
			update.Value("settings", "jsonb_set(COALESCE(NULLIF(settings, 'null'::jsonb), '{}'::jsonb), '{suspendPolicy}', to_jsonb(?::text))", suspendPolicy).
				Returning("settings")
			payload["suspendPolicy"] = suspendPolicy
		}
		if _, err := update.Exec(ctx); err != nil {
			return fmt.Errorf("transition tenant %s to %s: %w", id, to, err)
		}
		if err := recordEvent(ctx, tx, id, "TenantStatusChanged", actor, payload); err != nil {
			return err
		}
		result, err = tenantFromModel(model)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// --- MembershipStore --------------------------------------------------------

// ListMemberships lists memberships by tenant, by subject, or both. At least
// one filter must be set. Search matches the tenant username or directory display
// name; Role restricts the result to memberships holding that role.
func (s *TenancyStore) ListMemberships(ctx context.Context, opt tenant.ListMembershipsOptions) ([]tenant.Membership, error) {
	if opt.TenantID == "" && opt.SubjectID == "" {
		return nil, fmt.Errorf("%w: membership listing requires a tenant or subject filter", tenant.ErrInvalidArgument)
	}
	var models []TenantMembershipModel
	q := s.db.NewSelect().Model(&models).Column("tm.*").Join("LEFT JOIN users AS usr ON usr.id = tm.subject_id").Where(tenantMemberPredicate).Order("tm.created_at ASC", "tm.id ASC")
	if opt.IncludeRoleEligibility {
		q = q.ColumnExpr("COALESCE(("+activeAdministratorAccount+"), false) AS role_eligible", tenant.MembershipStatusActive, tenant.SubjectTypeUser, tenant.UserStatusActive)
	}
	if opt.TenantID != "" {
		q = q.Where("tm.tenant_id = ?", opt.TenantID)
	}
	if opt.SubjectID != "" {
		q = q.Where("tm.subject_id = ?", opt.SubjectID)
	}
	if opt.Role != "" {
		q = q.Where("? = ANY(tm.roles)", opt.Role)
	}
	if opt.Search != "" {
		q = q.Where("(tm.username ILIKE ? OR usr.display_name ILIKE ?)", "%"+opt.Search+"%", "%"+opt.Search+"%")
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("list memberships: %w", err)
	}
	result := make([]tenant.Membership, 0, len(models))
	for i := range models {
		result = append(result, membershipFromModel(&models[i]))
	}
	return result, nil
}

// countOtherActiveOwners counts the Active TenantOwner memberships of tenantID
// other than excludeMembershipID. It runs inside a transaction that already
// holds the tenant row lock, so the count cannot race a concurrent mutation.
func countOtherActiveOwners(ctx context.Context, tx bun.Tx, tenantID, excludeMembershipID string) (int, error) {
	q := tx.NewSelect().Model((*TenantMembershipModel)(nil)).
		Where(tenantMemberPredicate).
		Where("tm.tenant_id = ?", tenantID).
		Where("? = ANY(tm.roles)", tenant.RoleTenantOwner).
		Where("tm.status = ?", string(tenant.MembershipStatusActive))
	if excludeMembershipID != "" {
		q = q.Where("tm.id != ?", excludeMembershipID)
	}
	count, err := q.Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("count active owners of tenant %s: %w", tenantID, err)
	}
	return count, nil
}

// countAdministrativeMemberships counts the Active memberships of tenantID that
// hold an administrative role, other than excludeMembershipID. Like
// countOtherActiveOwners it runs inside a transaction holding the tenant row
// lock, so the administrative budget cannot be overrun by concurrent writes.
func countAdministrativeMemberships(ctx context.Context, tx bun.Tx, tenantID, excludeMembershipID string) (int, error) {
	q := tx.NewSelect().Model((*TenantMembershipModel)(nil)).
		Where(tenantMemberPredicate).
		Where("tm.tenant_id = ?", tenantID).
		Where("(? = ANY(tm.roles) OR ? = ANY(tm.roles))", tenant.RoleTenantOwner, tenant.RoleTenantAdmin).
		Where("tm.status = ?", string(tenant.MembershipStatusActive))
	if excludeMembershipID != "" {
		q = q.Where("tm.id != ?", excludeMembershipID)
	}
	count, err := q.Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("count administrative memberships of tenant %s: %w", tenantID, err)
	}
	return count, nil
}

// The operator may provision real members in any tenant, but may never be the
// membership subject. A reserved ID stays protected even without a directory row.
func assertTenantSubject(ctx context.Context, tx bun.Tx, subjectID string) error {
	if subjectID != tenant.ReservedAdminUserID {
		operator, err := tx.NewSelect().Model((*UserModel)(nil)).
			Where("usr.id = ? AND usr.platform_role = ?", subjectID, tenant.PlatformRoleAdmin).
			Exists(ctx)
		if err != nil {
			return fmt.Errorf("read platform role of %s: %w", subjectID, err)
		}
		if !operator {
			return nil
		}
	}
	return fmt.Errorf("%w: subject %s", tenant.ErrProtectedSubject, subjectID)
}

// UpsertMembership creates or updates the membership of a subject. Gateway member
// routes use CreateMembership and UpdateMembership to bind writes to the authorized state.
func (s *TenancyStore) UpsertMembership(ctx context.Context, m tenant.Membership, actor string) (*tenant.Membership, error) {
	return s.writeMembership(ctx, m, actor, membershipUpsert, nil)
}

// CreateMembership adds a subject and rejects an existing membership.
func (s *TenancyStore) CreateMembership(ctx context.Context, m tenant.Membership, actor string) (*tenant.Membership, error) {
	return s.writeMembership(ctx, m, actor, membershipCreate, nil)
}

// UpdateMembership applies roles to the membership ID and revision used for authorization.
func (s *TenancyStore) UpdateMembership(ctx context.Context, m tenant.Membership, actor string) (*tenant.Membership, error) {
	if m.ID == "" || m.Revision < 1 {
		return nil, fmt.Errorf("%w: membership update requires an ID and revision", tenant.ErrInvalidArgument)
	}
	return s.writeMembership(ctx, m, actor, membershipUpdate, nil)
}

// CreateMemberWithAccount rolls back the new account if adding the membership fails.
func (s *TenancyStore) CreateMemberWithAccount(ctx context.Context, m tenant.Membership, actor, username, hash string) (*tenant.Membership, error) {
	if m.TenantID == tenant.DefaultID && username == "user" {
		return nil, tenant.ErrUsernameTaken
	}
	m.SubjectID = tenant.NewID(tenant.UserIDPrefix)
	m.Username = username
	return s.writeMembership(ctx, m, actor, membershipCreate, func(ctx context.Context, tx bun.Tx) error {
		return insertLocalAccount(ctx, tx, m.SubjectID, username, hash, "", time.Now().UTC())
	})
}

type membershipWriteMode int

const (
	membershipCreate membershipWriteMode = iota
	membershipUpdate
	membershipUpsert
)

func (s *TenancyStore) writeMembership(ctx context.Context, m tenant.Membership, actor string, mode membershipWriteMode, provision func(context.Context, bun.Tx) error) (*tenant.Membership, error) {
	if m.TenantID == "" || m.SubjectID == "" || len(m.Roles) == 0 {
		return nil, fmt.Errorf("%w: membership requires tenantId, subjectId and roles", tenant.ErrInvalidArgument)
	}
	if m.SubjectType == "" {
		m.SubjectType = tenant.SubjectTypeUser
	}
	var result *tenant.Membership
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := lockTenant(ctx, tx, m.TenantID); err != nil {
			return err
		}
		if provision != nil {
			if err := provision(ctx, tx); err != nil {
				return err
			}
		}
		if err := assertTenantSubject(ctx, tx, m.SubjectID); err != nil {
			return err
		}
		existing, err := membershipBySubject(ctx, tx, m.TenantID, m.SubjectID)
		if err != nil {
			return err
		}
		switch mode {
		case membershipCreate:
			if existing != nil {
				return fmt.Errorf("%w: subject already belongs to tenant %s", tenant.ErrConflict, m.TenantID)
			}
		case membershipUpdate:
			if existing == nil || existing.ID != m.ID || existing.Revision != m.Revision {
				return fmt.Errorf("%w: membership changed since authorization", tenant.ErrConflict)
			}
		}
		result, err = saveMembershipRoles(ctx, tx, m, existing, actor)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func membershipBySubject(ctx context.Context, tx bun.Tx, tenantID, subjectID string) (*TenantMembershipModel, error) {
	var existing TenantMembershipModel
	err := tx.NewSelect().Model(&existing).Where("tm.tenant_id = ? AND tm.subject_id = ?", tenantID, subjectID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load membership of %s in %s: %w", subjectID, tenantID, err)
	}
	return &existing, nil
}

// saveMembershipRoles runs with the tenant row locked. A nil existing row requests an insert.
func saveMembershipRoles(ctx context.Context, tx bun.Tx, m tenant.Membership, existing *TenantMembershipModel, actor string) (*tenant.Membership, error) {
	if tenant.IsAdministrativeRoleSet(m.Roles) && (existing == nil || !tenant.IsAdministrativeRoleSet(existing.Roles)) {
		count, err := countAdministrativeMemberships(ctx, tx, m.TenantID, "")
		if err != nil {
			return nil, err
		}
		if count >= tenant.MaxTenantAdmins {
			return nil, fmt.Errorf("%w: tenant %s already has %d administrative members", tenant.ErrAdminLimit, m.TenantID, count)
		}
	}
	if existing != nil && slices.Contains(existing.Roles, tenant.RoleTenantOwner) && !slices.Contains(m.Roles, tenant.RoleTenantOwner) && existing.Status == string(tenant.MembershipStatusActive) {
		others, err := countOtherActiveOwners(ctx, tx, m.TenantID, existing.ID)
		if err != nil {
			return nil, err
		}
		if others == 0 {
			return nil, fmt.Errorf("%w: cannot demote the last owner of tenant %s", tenant.ErrLastOwner, m.TenantID)
		}
	}
	return persistMembershipRoles(ctx, tx, m, existing, actor)
}

// persistMembershipRoles records the role change and audit event after the caller
// has checked the role policy under the tenant row lock.
func persistMembershipRoles(ctx context.Context, tx bun.Tx, m tenant.Membership, existing *TenantMembershipModel, actor string) (*tenant.Membership, error) {
	now := time.Now().UTC()
	event := "MemberRolesChanged"
	if existing == nil {
		existing = &TenantMembershipModel{
			Username:    m.Username,
			TenantID:    m.TenantID,
			SubjectID:   m.SubjectID,
			SubjectType: string(m.SubjectType),
			Roles:       slices.Clone(m.Roles),
			Status:      string(tenant.MembershipStatusActive),
			JoinedAt:    &now,
			CreatedAt:   now,
			UpdatedAt:   now,
			Revision:    1,
		}
		if err := insertMembershipWithRetry(ctx, tx, existing); err != nil {
			return nil, err
		}
		event = "MemberAdded"
	} else {
		existing.Roles = slices.Clone(m.Roles)
		existing.UpdatedAt = now
		existing.Revision++
		if _, err := tx.NewUpdate().Model(existing).Column("roles", "updated_at", "revision").WherePK().Exec(ctx); err != nil {
			return nil, fmt.Errorf("update membership %s: %w", existing.ID, err)
		}
	}
	if err := recordEvent(ctx, tx, m.TenantID, event, actor, map[string]any{"subjectId": m.SubjectID, "roles": m.Roles}); err != nil {
		return nil, err
	}
	result := membershipFromModel(existing)
	return &result, nil
}

// TransferOwner serializes selection and all membership and audit writes with
// every other membership mutation for this tenant.
func (s *TenancyStore) TransferOwner(ctx context.Context, tenantID, subjectID, actor string) (*tenant.Membership, []string, error) {
	var promoted *tenant.Membership
	var demoted []string
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := lockTenant(ctx, tx, tenantID); err != nil {
			return err
		}
		if err := assertTenantSubject(ctx, tx, subjectID); err != nil {
			return err
		}
		existing, err := membershipBySubject(ctx, tx, tenantID, subjectID)
		if err != nil {
			return err
		}
		target := tenant.Membership{TenantID: tenantID, SubjectID: subjectID, SubjectType: tenant.SubjectTypeUser, Roles: []string{tenant.RoleTenantOwner}}
		if existing != nil && existing.Status != string(tenant.MembershipStatusActive) {
			return fmt.Errorf("%w: owner membership is inactive", tenant.ErrConflict)
		}
		if existing != nil && slices.Equal(existing.Roles, target.Roles) {
			m := membershipFromModel(existing)
			promoted = &m
		} else {
			promoted, err = saveMembershipRoles(ctx, tx, target, existing, actor)
			if err != nil {
				return err
			}
		}

		var others []TenantMembershipModel
		if err := tx.NewSelect().Model(&others).Where(tenantMemberPredicate).
			Where("tm.tenant_id = ? AND tm.subject_id <> ? AND ? = ANY(tm.roles)", tenantID, subjectID, tenant.RoleTenantOwner).
			Order("tm.id").Scan(ctx); err != nil {
			return fmt.Errorf("load owners for transfer: %w", err)
		}
		for i := range others {
			m := membershipFromModel(&others[i])
			m.Roles = slices.DeleteFunc(m.Roles, func(role string) bool { return role == tenant.RoleTenantOwner })
			if !slices.Contains(m.Roles, tenant.RoleTenantAdmin) {
				m.Roles = append(m.Roles, tenant.RoleTenantAdmin)
			}
			if _, err := saveMembershipRoles(ctx, tx, m, &others[i], actor); err != nil {
				return err
			}
			demoted = append(demoted, m.SubjectID)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return promoted, demoted, nil
}

// insertMembershipWithRetry inserts a membership, regenerating the generated
// ID on primary-key conflict a bounded number of times. A (tenant, subject)
// unique violation is a genuine conflict and maps to tenant.ErrConflict.
func insertMembershipWithRetry(ctx context.Context, tx bun.Tx, model *TenantMembershipModel) error {
	// Existing directory users initially use their global name in a new
	// membership. External subjects may have no entry in the local directory.
	// Lock even when provisioning supplied a local alias. Account deletion
	// holds this row through its membership check and credential removal.
	if model.SubjectType == string(tenant.SubjectTypeUser) {
		var name, status string
		err := tx.QueryRowContext(ctx, "SELECT username,status FROM users WHERE id = ? FOR UPDATE", model.SubjectID).Scan(&name, &status)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			// External identities need no local directory row.
		case err != nil:
			return err
		case status == "Deleted":
			return fmt.Errorf("%w: account was deleted", tenant.ErrConflict)
		case model.Username == "":
			model.Username = name
		}
	}
	for attempt := 0; attempt < idInsertRetries; attempt++ {
		model.ID = tenant.NewID(tenant.MembershipIDPrefix)
		result, err := tx.NewInsert().Model(model).On("CONFLICT (id) DO NOTHING").Exec(ctx)
		if isUniqueViolation(err, "idx_memberships_tenant_username") {
			return tenant.ErrUsernameTaken
		}
		if isUniqueViolation(err, "idx_memberships_tenant_subject") {
			return fmt.Errorf("%w: subject %s is already a member of tenant %s: %w", tenant.ErrConflict, model.SubjectID, model.TenantID, err)
		}
		if err != nil {
			return fmt.Errorf("insert membership: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 1 {
			return nil
		}
	}
	return fmt.Errorf("%w: membership ID generation conflicted %d times", tenant.ErrConflict, idInsertRetries)
}

// DeleteMembership removes a member physically. Removing the last active owner
// returns an error wrapping tenant.ErrLastOwner. The removal event is recorded
// in the same transaction.
func (s *TenancyStore) DeleteMembership(ctx context.Context, tenantID, memberID, actor string) error {
	return s.deleteMembership(ctx, tenantID, memberID, nil, actor)
}

// DeleteMembershipAtRevision removes the membership only at its authorized revision.
func (s *TenancyStore) DeleteMembershipAtRevision(ctx context.Context, tenantID, memberID string, revision int64, actor string) error {
	if revision < 1 {
		return fmt.Errorf("%w: membership deletion requires a revision", tenant.ErrInvalidArgument)
	}
	return s.deleteMembership(ctx, tenantID, memberID, &revision, actor)
}

func (s *TenancyStore) deleteMembership(ctx context.Context, tenantID, memberID string, revision *int64, actor string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := lockTenant(ctx, tx, tenantID); err != nil {
			return err
		}
		existing := new(TenantMembershipModel)
		err := tx.NewSelect().Model(existing).
			Where("tm.tenant_id = ? AND tm.id = ?", tenantID, memberID).
			Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			if revision != nil {
				return fmt.Errorf("%w: membership changed since authorization", tenant.ErrConflict)
			}
			return fmt.Errorf("%w: membership %q in tenant %q", tenant.ErrNotFound, memberID, tenantID)
		}
		if err != nil {
			return fmt.Errorf("load membership %s: %w", memberID, err)
		}
		if revision != nil && existing.Revision != *revision {
			return fmt.Errorf("%w: membership changed since authorization", tenant.ErrConflict)
		}
		// A legacy platform-operator row is outside tenant membership management.
		if err := assertTenantSubject(ctx, tx, existing.SubjectID); err != nil {
			return err
		}
		if slices.Contains(existing.Roles, tenant.RoleTenantOwner) && existing.Status == string(tenant.MembershipStatusActive) {
			others, err := countOtherActiveOwners(ctx, tx, tenantID, existing.ID)
			if err != nil {
				return err
			}
			if others == 0 {
				return fmt.Errorf("%w: cannot remove the last owner of tenant %s", tenant.ErrLastOwner, tenantID)
			}
		}
		if _, err := tx.NewDelete().Model(existing).WherePK().Exec(ctx); err != nil {
			return fmt.Errorf("delete membership %s: %w", memberID, err)
		}
		return recordEvent(ctx, tx, tenantID, "MemberRemoved", actor, map[string]string{
			"subjectId": existing.SubjectID, "membershipId": existing.ID,
		})
	})
}

// --- PreferenceStore --------------------------------------------------------

// Preferences returns the stored tenant preferences of a subject.
func (s *TenancyStore) Preferences(ctx context.Context, subjectID string) (*tenant.Preferences, error) {
	model := new(UserTenantPreferenceModel)
	err := s.db.NewSelect().Model(model).Where("utp.subject_id = ?", subjectID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: preferences of subject %q", tenant.ErrNotFound, subjectID)
	}
	if err != nil {
		return nil, fmt.Errorf("get preferences of %s: %w", subjectID, err)
	}
	return &tenant.Preferences{
		SubjectID:       model.SubjectID,
		DefaultTenantID: model.DefaultTenantID,
		LastTenantID:    model.LastTenantID,
		UpdatedAt:       model.UpdatedAt,
	}, nil
}

// SetLastTenant upserts the subject's most recently used tenant.
func (s *TenancyStore) SetLastTenant(ctx context.Context, subjectID, tenantID string) error {
	if subjectID == "" {
		return fmt.Errorf("%w: subjectId is required", tenant.ErrInvalidArgument)
	}
	model := &UserTenantPreferenceModel{
		SubjectID:    subjectID,
		LastTenantID: tenantID,
		UpdatedAt:    time.Now().UTC(),
	}
	_, err := s.db.NewInsert().Model(model).
		On("CONFLICT (subject_id) DO UPDATE").
		Set("last_tenant_id = EXCLUDED.last_tenant_id").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("set last tenant of %s: %w", subjectID, err)
	}
	return nil
}

// --- UsageBindingStore ------------------------------------------------------

// CreateUsageBinding grants a tenant usage of an infrastructure resource. A
// second exclusive binding on the same resource, or a duplicate binding for
// the same (resource, tenant), returns an error wrapping tenant.ErrConflict.
func (s *TenancyStore) CreateUsageBinding(ctx context.Context, b tenant.UsageBinding) (*tenant.UsageBinding, error) {
	if b.ResourceKind == "" || b.ResourceName == "" || b.TenantID == "" {
		return nil, fmt.Errorf("%w: usage binding requires resourceKind, resourceName, and tenantId", tenant.ErrInvalidArgument)
	}
	if b.BindingType != tenant.BindingTypeExclusive && b.BindingType != tenant.BindingTypeShared {
		return nil, fmt.Errorf("%w: unknown binding type %q", tenant.ErrInvalidArgument, b.BindingType)
	}
	if b.BindingType == tenant.BindingTypeExclusive && b.ExpiresAt != nil {
		return nil, fmt.Errorf("%w: exclusive bindings cannot expire", tenant.ErrInvalidArgument)
	}
	if len(b.AllowedOperations) == 0 {
		b.AllowedOperations = []string{tenant.BindingOperationUse}
	}

	var lastErr error
	for attempt := 0; attempt < idInsertRetries; attempt++ {
		model := &ResourceUsageBindingModel{
			ID:                tenant.NewID(usageBindingIDPrefix),
			ResourceKind:      b.ResourceKind,
			ResourceName:      b.ResourceName,
			TenantID:          b.TenantID,
			BindingType:       string(b.BindingType),
			AllowedOperations: slices.Clone(b.AllowedOperations),
			ExpiresAt:         b.ExpiresAt,
			CreatedBy:         b.CreatedBy,
			CreatedAt:         time.Now().UTC(),
		}
		var err error
		if b.ResourceKind == "Node" && b.BindingType == tenant.BindingTypeExclusive {
			err = s.withNodeAllocationLock(ctx, func(ctx context.Context, tx bun.Tx) error {
				_, err := tx.NewInsert().Model(model).Exec(ctx)
				return err
			})
		} else {
			_, err = s.db.NewInsert().Model(model).Exec(ctx)
		}
		if err == nil {
			result := bindingFromModel(model)
			return &result, nil
		}
		if isUniqueViolation(err, "resource_usage_bindings_pkey") {
			lastErr = err
			continue
		}
		if isUniqueViolation(err, "") {
			// idx_usage_bindings_exclusive or idx_usage_bindings_resource_tenant.
			return nil, fmt.Errorf("%w: binding for %s/%s already exists: %w", tenant.ErrConflict, b.ResourceKind, b.ResourceName, err)
		}
		return nil, fmt.Errorf("insert usage binding: %w", err)
	}
	return nil, fmt.Errorf("%w: usage binding ID generation conflicted %d times: %w", tenant.ErrConflict, idInsertRetries, lastErr)
}

// withNodeAllocationLock serializes changes that restrict Node access with
// allocation-backed dispatch, which takes the shared lock through Task creation.
func (s *TenancyStore) withNodeAllocationLock(ctx context.Context, write func(context.Context, bun.Tx) error) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('rlark.node-scheduling.v1'))"); err != nil {
			return fmt.Errorf("lock node allocation: %w", err)
		}
		return write(ctx, tx)
	})
}

// ReleaseNode holds the allocation lock until the external occupancy read and
// binding deletion both complete.
func (s *TenancyStore) ReleaseNode(ctx context.Context, id string, check func(context.Context) error) error {
	return s.withNodeAllocationLock(ctx, func(ctx context.Context, tx bun.Tx) error {
		if err := check(ctx); err != nil {
			return err
		}
		return NewTenancyStore(tx).DeleteUsageBinding(ctx, id)
	})
}

// DeleteUsageBinding releases a binding by ID.
func (s *TenancyStore) DeleteUsageBinding(ctx context.Context, id string) error {
	res, err := s.db.NewDelete().Model((*ResourceUsageBindingModel)(nil)).Where("rub.id = ?", id).Exec(ctx)
	if err != nil {
		return fmt.Errorf("delete usage binding %s: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("delete usage binding %s: %w", id, err)
	} else if n == 0 {
		return fmt.Errorf("%w: usage binding %q", tenant.ErrNotFound, id)
	}
	return nil
}

// NodeSchedulingGrants checks the same live projection used by the dispatcher.
// Keep both reads in one statement so a concurrent reassignment cannot split them.
func (s *TenancyStore) NodeSchedulingGrants(ctx context.Context, tenantID string) (map[string]bool, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("%w: missing scheduling tenant", tenant.ErrInvalidArgument)
	}
	var names []string
	err := s.db.NewRaw(`SELECT own.resource_name FROM rlark_node_scheduling_v1 AS own
        WHERE own.tenant_id = ? AND own.schedulable
          AND NOT EXISTS (
              SELECT 1 FROM rlark_node_scheduling_v1 AS other
              WHERE other.resource_name = own.resource_name
                AND other.exclusive AND other.tenant_id <> own.tenant_id
          )`, tenantID).Scan(ctx, &names)
	if err != nil {
		return nil, fmt.Errorf("read node scheduling grants: %w", err)
	}
	grants := make(map[string]bool, len(names))
	for _, name := range names {
		grants[name] = true
	}
	return grants, nil
}

// ListUsageBindings lists bindings matching the filter.
func (s *TenancyStore) ListUsageBindings(ctx context.Context, opt tenant.ListUsageBindingsOptions) ([]tenant.UsageBinding, error) {
	var models []ResourceUsageBindingModel
	q := s.db.NewSelect().Model(&models).Order("created_at ASC", "id ASC")
	if opt.ResourceKind != "" {
		q = q.Where("rub.resource_kind = ?", opt.ResourceKind)
	}
	if opt.ResourceName != "" {
		q = q.Where("rub.resource_name = ?", opt.ResourceName)
	}
	if opt.TenantID != "" {
		q = q.Where("rub.tenant_id = ?", opt.TenantID)
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("list usage bindings: %w", err)
	}
	result := make([]tenant.UsageBinding, 0, len(models))
	for i := range models {
		result = append(result, bindingFromModel(&models[i]))
	}
	return result, nil
}
