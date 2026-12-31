package tenantstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// Interface conformance for the user-directory entry points.
var (
	_ tenant.UserStore       = (*TenancyStore)(nil)
	_ tenant.CredentialStore = (*TenancyStore)(nil)
	_ tenant.EventStore      = (*TenancyStore)(nil)
	_ tenant.OverviewStore   = (*TenancyStore)(nil)
)

func userFromModel(m *UserModel) *tenant.User {
	return &tenant.User{
		UsernameChangedAt: m.UsernameChangedAt,
		ID:                m.ID,
		LoginTenantID:     m.LoginTenantID,
		Username:          m.Username,
		DisplayName:       m.DisplayName,
		PlatformRole:      m.PlatformRole,
		Status:            tenant.UserStatus(m.Status),
		CreatedAt:         m.CreatedAt,
		UpdatedAt:         m.UpdatedAt,
	}
}

// GetUserByID resolves a session subject by the immutable directory primary key.
func (s *TenancyStore) GetUserByID(ctx context.Context, id string) (*tenant.User, error) {
	model := &UserModel{ID: id}
	err := s.db.NewSelect().Model(model).WherePK().Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: user ID %q", tenant.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get user by ID: %w", err)
	}
	return userFromModel(model), nil
}

// GetUserByUsername resolves a globally unique directory name.
func (s *TenancyStore) GetUserByUsername(ctx context.Context, username string) (*tenant.User, error) {
	if username == "" {
		return nil, fmt.Errorf("%w: username is required", tenant.ErrInvalidArgument)
	}
	var u UserModel
	err := s.db.NewSelect().Model(&u).Where("usr.username = ?", username).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, tenant.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("look up directory username: %w", err)
	}
	return userFromModel(&u), nil
}

// ResolveLegacyUsername serves unscoped legacy sessions and administrative
// writes. The directory name identifies the account. A membership name can
// make the input ambiguous, but only identifies an account inside its tenant.
func (s *TenancyStore) ResolveLegacyUsername(ctx context.Context, name string) (*tenant.User, error) {
	var users []UserModel
	err := s.db.NewSelect().Model(&users).Where(`usr.username = ? OR EXISTS (
		SELECT 1 FROM tenant_memberships m WHERE m.subject_id = usr.id
		AND m.subject_type = 'User' AND m.username = ?)`, name, name).Limit(2).Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve legacy username: %w", err)
	}
	switch len(users) {
	case 0:
		return nil, tenant.ErrNotFound
	case 1:
		if users[0].Username != name {
			return nil, tenant.ErrNotFound
		}
		return userFromModel(&users[0]), nil
	default:
		return nil, tenant.ErrAmbiguousUsername
	}
}

// GetTenantLoginUser resolves both parts of a login before reading the credential.
// Membership is required even for an account originally provisioned for this tenant.
func (s *TenancyStore) GetTenantLoginUser(ctx context.Context, username, qualifier string) (*tenant.User, string, error) {
	var matches []struct {
		UserModel
		TenantID string `bun:"tenant_id"`
	}
	err := s.db.NewSelect().TableExpr("users AS usr").ColumnExpr("usr.*, t.id AS tenant_id").
		Join("JOIN tenant_memberships tm ON tm.subject_id = usr.id").
		Join("JOIN tenants t ON t.id = tm.tenant_id").
		Where("tm.username = ? AND usr.status = ? AND usr.platform_role <> ?", username, tenant.UserStatusActive, tenant.PlatformRoleAdmin).
		Where("tm.subject_type = ? AND tm.status = ?", tenant.SubjectTypeUser, tenant.MembershipStatusActive).
		Where("t.id = (SELECT min(id) FROM tenants WHERE (id = ? OR display_name = ?) AND deleted_at IS NULL AND status IN (?, ?) HAVING count(*) = 1)", qualifier, qualifier, tenant.StatusActive, tenant.StatusSuspended).
		Where("(usr.login_tenant_id IS NULL OR usr.login_tenant_id = t.id)").Limit(2).Scan(ctx, &matches)
	if err != nil {
		return nil, "", fmt.Errorf("resolve tenant login: %w", err)
	}
	if len(matches) != 1 {
		return nil, "", tenant.ErrNotFound
	}
	return userFromModel(&matches[0].UserModel), matches[0].TenantID, nil
}

// ListUsers returns all directory entries ordered by username.
func (s *TenancyStore) ListUsers(ctx context.Context) ([]tenant.User, error) {
	var models []UserModel
	if err := s.db.NewSelect().Model(&models).Order("username ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	result := make([]tenant.User, 0, len(models))
	for i := range models {
		result = append(result, *userFromModel(&models[i]))
	}
	return result, nil
}

// ListTenantIDsBySubject returns the IDs of tenants the subject is an active
// member of, ordered by membership creation time.
func (s *TenancyStore) ListTenantIDsBySubject(ctx context.Context, subjectID string) ([]string, error) {
	if subjectID == "" {
		return nil, fmt.Errorf("%w: subjectId is required", tenant.ErrInvalidArgument)
	}
	var ids []string
	err := s.db.NewSelect().Model((*TenantMembershipModel)(nil)).
		Column("tm.tenant_id").
		Where(tenantMemberPredicate).
		Where("tm.subject_id = ?", subjectID).
		Where("tm.status = ?", string(tenant.MembershipStatusActive)).
		Order("created_at ASC", "id ASC").
		Scan(ctx, &ids)
	if err != nil {
		return nil, fmt.Errorf("list tenant ids of %s: %w", subjectID, err)
	}
	return ids, nil
}

// GetCredential returns the password credential of a subject.
func (s *TenancyStore) GetCredential(ctx context.Context, subjectID string) (*tenant.Credential, error) {
	if subjectID == "" {
		return nil, fmt.Errorf("%w: subjectId is required", tenant.ErrInvalidArgument)
	}
	model := new(UserCredentialModel)
	err := s.db.NewSelect().Model(model).Where("uc.subject_id = ?", subjectID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: credential of subject %q", tenant.ErrNotFound, subjectID)
	}
	if err != nil {
		return nil, fmt.Errorf("get credential of %s: %w", subjectID, err)
	}
	return &tenant.Credential{
		SubjectID:          model.SubjectID,
		PasswordHash:       model.PasswordHash,
		MustChangePassword: model.MustChangePassword,
		UpdatedAt:          model.UpdatedAt,
	}, nil
}

// SeedCredential copies a validated application password hash at startup.
// A concurrent seed or password change for the same subject wins over the import.
func (s *TenancyStore) SeedCredential(ctx context.Context, subjectID, passwordHash string) error {
	if subjectID == "" || passwordHash == "" {
		return fmt.Errorf("%w: subjectId and passwordHash are required", tenant.ErrInvalidArgument)
	}
	model := &UserCredentialModel{SubjectID: subjectID, PasswordHash: passwordHash, UpdatedAt: time.Now().UTC()}
	if _, err := s.db.NewInsert().Model(model).On("CONFLICT (subject_id) DO NOTHING").Exec(ctx); err != nil {
		return fmt.Errorf("seed credential of %s: %w", subjectID, err)
	}
	return nil
}

// SetCredential upserts the password hash and must-change flag of a subject.
func (s *TenancyStore) SetCredential(ctx context.Context, subjectID, passwordHash string, mustChange bool) error {
	if subjectID == "" || passwordHash == "" {
		return fmt.Errorf("%w: subjectId and passwordHash are required", tenant.ErrInvalidArgument)
	}
	// Take the same lock as account deletion. A concurrent delete either
	// removes this credential or commits first and prevents its recreation.
	result, err := s.db.ExecContext(ctx, `INSERT INTO user_credentials(subject_id,password_hash,must_change_password,updated_at)
		SELECT id, ?, ?, now() FROM users WHERE id=? AND status=? FOR UPDATE
		ON CONFLICT (subject_id) DO UPDATE SET password_hash=EXCLUDED.password_hash,
		must_change_password=EXCLUDED.must_change_password, updated_at=EXCLUDED.updated_at`,
		passwordHash, mustChange, subjectID, tenant.UserStatusActive)
	if err != nil {
		return fmt.Errorf("set credential of %s: %w", subjectID, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count credential writes: %w", err)
	}
	if n == 0 {
		return tenant.ErrNotFound
	}
	return nil
}

// SetDefaultTenant upserts the subject's explicit default tenant. Membership
// validation is the caller's responsibility.
func (s *TenancyStore) SetDefaultTenant(ctx context.Context, subjectID, tenantID string) error {
	if subjectID == "" {
		return fmt.Errorf("%w: subjectId is required", tenant.ErrInvalidArgument)
	}
	model := &UserTenantPreferenceModel{
		SubjectID:       subjectID,
		DefaultTenantID: tenantID,
		UpdatedAt:       time.Now().UTC(),
	}
	_, err := s.db.NewInsert().Model(model).
		On("CONFLICT (subject_id) DO UPDATE").
		Set("default_tenant_id = EXCLUDED.default_tenant_id").
		Set("updated_at = EXCLUDED.updated_at").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("set default tenant of %s: %w", subjectID, err)
	}
	return nil
}

// defaultEventLimit and maxEventLimit bound ListTenantEvents.
const (
	defaultEventLimit = 20
	maxEventLimit     = 100
)

// ListTenantEvents returns the most recent audit events of a tenant, newest
// first. limit <= 0 applies the default; the hard cap is 100.
func (s *TenancyStore) ListTenantEvents(ctx context.Context, tenantID string, limit int) ([]tenant.Event, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("%w: tenantId is required", tenant.ErrInvalidArgument)
	}
	if limit <= 0 {
		limit = defaultEventLimit
	}
	if limit > maxEventLimit {
		limit = maxEventLimit
	}
	var models []TenantEventModel
	err := s.db.NewSelect().Model(&models).
		Where("tev.tenant_id = ?", tenantID).
		Order("occurred_at DESC", "id DESC").
		Limit(limit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list tenant events of %s: %w", tenantID, err)
	}
	result := make([]tenant.Event, 0, len(models))
	for i := range models {
		m := &models[i]
		result = append(result, tenant.Event{
			ID:         m.ID,
			TenantID:   m.TenantID,
			Type:       m.Type,
			Actor:      m.Actor,
			Payload:    m.Payload,
			OccurredAt: m.OccurredAt,
		})
	}
	return result, nil
}

// WorkloadCounter counts the live Jobs and Workflows owned by a tenant.
//
// The tenant extension does not own the core resource tables, so the counts are
// supplied by the assembly that has access to them instead of being read from
// foreign tables inside this package. The overview requires a counter.
type WorkloadCounter interface {
	CountTenantWorkloads(ctx context.Context, tenantID string) (jobs, workflows int, err error)
}

// WithWorkloadCounter returns the store with a workload counter attached. The
// store is otherwise unchanged, so callers can keep using the value they built.
func (s *TenancyStore) WithWorkloadCounter(counter WorkloadCounter) *TenancyStore {
	s.workloads = counter
	return s
}

// TenantOverview aggregates the member distribution, current (non-deleted)
// workload counts, and the most recent audit events of a tenant.
func (s *TenancyStore) TenantOverview(ctx context.Context, tenantID string) (*tenant.OverviewStats, error) {
	if _, err := s.GetTenant(ctx, tenantID); err != nil {
		return nil, err
	}
	memberships, err := s.ListMemberships(ctx, tenant.ListMembershipsOptions{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	byRole := map[string]int{}
	for _, m := range memberships {
		for _, r := range m.Roles {
			byRole[r]++
		}
	}
	if s.workloads == nil {
		return nil, errors.New("tenant workload counter is not configured")
	}
	jobs, workflows, err := s.workloads.CountTenantWorkloads(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("count tenant workloads: %w", err)
	}
	events, err := s.ListTenantEvents(ctx, tenantID, defaultEventLimit)
	if err != nil {
		return nil, err
	}
	return &tenant.OverviewStats{
		MembersTotal:  len(memberships),
		MembersByRole: byRole,
		Jobs:          jobs,
		Workflows:     workflows,
		RecentEvents:  events,
		ObservedAt:    time.Now().UTC(),
	}, nil
}

// RenameAccount changes the authenticated member's alias in the selected
// workspace. An unbound session addresses the global directory name.
// The account row serializes the seven-day cooldown across both operations.
func (s *TenancyStore) RenameAccount(ctx context.Context, id, tenantID, username string) error {
	if err := tenant.ValidateDisplayName(username); err != nil {
		return fmt.Errorf("%w: invalid account name", tenant.ErrInvalidArgument)
	}
	if id == tenant.ReservedAdminUserID || id == tenant.ReservedUserUserID {
		return tenant.ErrProtectedSubject
	}
	if username == "admin" || (username == "user" && (tenantID == "" || tenantID == tenant.DefaultID)) {
		return tenant.ErrUsernameTaken
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if tenantID != "" {
			if _, err := lockTenant(ctx, tx, tenantID); err != nil {
				return err
			}
		}
		var last sql.NullTime
		var current string
		if err := tx.QueryRowContext(ctx, "SELECT username,username_changed_at FROM users WHERE id=? FOR UPDATE", id).Scan(&current, &last); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return tenant.ErrNotFound
			}
			return err
		}
		if tenantID != "" {
			err := tx.QueryRowContext(ctx, `SELECT COALESCE(username, '') FROM tenant_memberships
				WHERE tenant_id=? AND subject_id=? AND subject_type='User' AND status='Active' FOR UPDATE`, tenantID, id).Scan(&current)
			if errors.Is(err, sql.ErrNoRows) {
				return tenant.ErrNotFound
			}
			if err != nil {
				return err
			}
		}
		if current == username {
			return nil
		}
		if last.Valid && time.Since(last.Time) < 7*24*time.Hour {
			return fmt.Errorf("%w: username can only change once in seven days", tenant.ErrConflict)
		}
		var err error
		if tenantID == "" {
			_, err = tx.ExecContext(ctx, "UPDATE users SET username=?, updated_at=now(), username_changed_at=now() WHERE id=?", username, id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE tenant_memberships SET username=?, updated_at=now(), revision=revision+1
				WHERE tenant_id=? AND subject_id=?`, username, tenantID, id)
			if err == nil {
				_, err = tx.ExecContext(ctx, "UPDATE users SET updated_at=now(), username_changed_at=now() WHERE id=?", id)
			}
		}
		if isUniqueViolation(err, "") {
			return tenant.ErrUsernameTaken
		}
		return err
	})
}

// RecordStorageDownload audits issuance of an object-specific download URL without the signature or credentials.
func (s *TenancyStore) RecordStorageDownload(ctx context.Context, tenantID, subjectID, classID, objectKey string, ttlSeconds int64) error {
	return recordEvent(ctx, s.db, tenantID, "StorageDownloadIssued", subjectID, map[string]any{"storageClass": classID, "objectKey": objectKey, "expiresIn": ttlSeconds})
}
