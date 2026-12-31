package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	gwtenant "github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/uptrace/bun/driver/pgdriver"
)

// Canonical user directory identifiers. They are stable business identities: the
// fixed-account login IDs ("admin", "user") are the legacy view of the same
// people, so both forms must resolve to one row instead of two.
const (
	ReservedAdminUserID = gwtenant.ReservedAdminUserID
	ReservedUserUserID  = gwtenant.ReservedUserUserID
)

// UserStatusActive is the only status the login path accepts. A disabled or
// deleted account keeps its row so that audit references stay resolvable.
const UserStatusActive = string(gwtenant.UserStatusActive)

// DatabaseUserSystemProvider implements UserProvider from the Gateway own
// PostgreSQL schema. It reads users and their credential material in separate
// tables so that an account authenticated by an external identity provider can
// exist without a local password row.
//
// The directoryschema package owns the shared account schema.
type DatabaseUserSystemProvider struct {
	db          *sql.DB
	withTenancy bool
	// Promote the existing optional write capabilities without adding them to
	// UserSystemProvider or coupling them to the login implementation.
	accountService
}

// NewDatabaseUserSystemProvider creates a provider over an existing connection
// pool. A nil pool yields a provider that fails closed instead of panicking.
func NewDatabaseUserSystemProvider(sqlDB *sql.DB) *DatabaseUserSystemProvider {
	return newDatabaseProvider(sqlDB, false)
}

// NewTenantDatabaseUserSystemProvider uses the schema initialized by Gateway.
// Missing tenancy tables are fatal to membership reads, never a standalone fallback.
func NewTenantDatabaseUserSystemProvider(db *sql.DB) *DatabaseUserSystemProvider {
	return newDatabaseProvider(db, true)
}

func newDatabaseProvider(sqlDB *sql.DB, withTenancy bool) *DatabaseUserSystemProvider {
	p := &DatabaseUserSystemProvider{db: sqlDB, withTenancy: withTenancy}
	if sqlDB != nil {
		p.accountService = accountService{store: sqlAccountStore{db: sqlDB, withTenancy: withTenancy}}
	}
	return p
}

// userColumns is the single projection used by every read path so that a User
// returned by List, Get and Authenticate is always assembled identically.
// A standalone directory created before tenant renames lacks the timestamp.
const userColumns = `u.id, u.username, u.display_name, u.platform_role, (to_jsonb(u)->>'username_changed_at')::timestamptz`

// List returns every active account without credential material.
func (p *DatabaseUserSystemProvider) List(ctx context.Context) ([]User, error) {
	if p.db == nil {
		return nil, errUserDatabaseUnavailable
	}
	standalone, err := standaloneDirectory(ctx, p.db, p.withTenancy)
	if err != nil {
		return nil, err
	}
	// Keep directory and membership rows in one snapshot, even with one connection.
	query := `SELECT ` + userColumns + `, NULL::text FROM users u WHERE u.status = $1 ORDER BY u.username`
	if !standalone {
		query = `SELECT ` + userColumns + `, m.tenant_id FROM users u
			LEFT JOIN tenant_memberships m ON m.subject_id=u.id AND m.status=$1 AND m.subject_type='User'
			WHERE u.status=$1 ORDER BY u.username, u.id, m.created_at, m.id`
	}
	rows, err := p.db.QueryContext(ctx, query, UserStatusActive)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer func() { _ = rows.Close() }() // Early scan failure releases the connection.
	var users []User
	for rows.Next() {
		var tenantID sql.NullString
		user, err := scanUser(rows, &tenantID)
		if err != nil {
			return nil, err
		}
		if len(users) == 0 || users[len(users)-1].ID != user.ID {
			user.TenantIDs = initialTenants(standalone && !platformOperator(&user))
			users = append(users, user)
		}
		if tenantID.Valid && !platformOperator(&user) {
			last := &users[len(users)-1]
			last.TenantIDs = append(last.TenantIDs, tenantID.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return users, nil
}

// Get returns one active account by identifier. A missing account is reported
// as a lookup failure rather than an authentication failure because the caller
// is already authenticated and only the subject is stale.
func (p *DatabaseUserSystemProvider) Get(ctx context.Context, id string) (*User, error) {
	if p.db == nil {
		return nil, errUserDatabaseUnavailable
	}
	row := p.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = $1 AND u.status = $2`, id, UserStatusActive)
	user, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("user %q: %w", id, ErrUserNotFound)
	}
	if err != nil {
		return nil, err
	}
	if err := p.attachTenants(ctx, &user); err != nil {
		return nil, err
	}
	return &user, nil
}

const bareLoginCandidates = `SELECT u.id, ''::text AS tenant_id FROM users u WHERE u.username = $1 AND u.status = $2`

// Use the membership name when the column exists. A missing column identifies
// the old directory schema, where the global name was also the local login.
const qualifiedLoginCandidates = `WITH matched_tenant AS (
	SELECT min(id) AS id FROM tenants
	WHERE (id = $3 OR display_name = $3) AND status IN ('Active','Suspended')
	AND to_jsonb(tenants)->>'deleted_at' IS NULL
	HAVING count(*) = 1
)
SELECT u.id, t.id AS tenant_id FROM users u
JOIN tenant_memberships m ON m.subject_id = u.id AND m.subject_type = 'User' AND m.status = $2
JOIN matched_tenant t ON t.id = m.tenant_id
WHERE u.status = $2 AND u.platform_role = 'user'
AND COALESCE(to_jsonb(u)->>'login_tenant_id', t.id) = t.id
AND CASE WHEN jsonb_exists(to_jsonb(m), 'username') THEN to_jsonb(m)->>'username' = $1
         ELSE u.username = $1 END`

// Select the identity before reading credentials. A missing password or multiple
// active identities cannot turn an ambiguous username into a successful login.
func (p *DatabaseUserSystemProvider) authenticate(ctx context.Context, password, candidates string, args ...any) (*User, string, error) {
	if p.db == nil {
		return nil, "", errUserDatabaseUnavailable
	}
	row := p.db.QueryRowContext(ctx, `WITH candidates AS (`+candidates+`),
	identity AS (SELECT min(id) AS id, min(tenant_id) AS tenant_id FROM candidates HAVING count(*) = 1)
	SELECT `+userColumns+`, c.password_hash, c.must_change_password, i.tenant_id FROM identity i
	JOIN users u ON u.id = i.id JOIN user_credentials c ON c.subject_id = u.id
	WHERE i.tenant_id <> '' OR to_jsonb(u)->>'login_tenant_id' IS NULL`, args...)
	var hash, tenantID string
	var mustChange bool
	user, err := scanUser(row, &hash, &mustChange, &tenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrInvalidCredentials
	}
	if err != nil {
		return nil, "", fmt.Errorf("read login identity: %w", err)
	}
	if user.Username == "admin" && user.ID != ReservedAdminUserID || user.Username == "user" && user.ID != ReservedUserUserID {
		return nil, "", ErrInvalidCredentials
	}
	if !CheckPassword(hash, password) {
		return nil, "", ErrInvalidCredentials
	}
	user.MustChangePassword = mustChange
	if err := p.attachTenants(ctx, &user); err != nil {
		return nil, "", err
	}
	return &user, tenantID, nil
}

func (p *DatabaseUserSystemProvider) Authenticate(ctx context.Context, username, password string) (*User, error) {
	user, _, err := p.authenticate(ctx, password, bareLoginCandidates, username, UserStatusActive)
	return user, err
}

func (p *DatabaseUserSystemProvider) AuthenticateInTenant(ctx context.Context, username, tenantName, password string) (*User, string, error) {
	if tenantName == "" {
		return nil, "", ErrInvalidCredentials
	}
	user, id, err := p.authenticate(ctx, password, qualifiedLoginCandidates, username, UserStatusActive, tenantName)
	if p.withTenancy || !isUndefinedTable(err) {
		return user, id, err
	}
	// A standalone directory has neither tenancy table. A partial installation
	// or an unavailable user/credential table remains a service error.
	standalone, checkErr := standaloneDirectory(ctx, p.db, p.withTenancy)
	if checkErr != nil {
		return nil, "", checkErr
	}
	if !standalone {
		return nil, "", err
	}
	t := tenant.DefaultTenant()
	if tenantName != t.Name && tenantName != t.ID {
		return nil, "", ErrInvalidCredentials
	}
	user, err = p.Authenticate(ctx, username, password)
	if err != nil {
		return nil, "", err
	}
	if user.Role == "admin" {
		return nil, "", ErrInvalidCredentials
	}
	return user, t.ID, nil
}

// ManagesLocalPasswords exposes the optional local account lifecycle.
func (*DatabaseUserSystemProvider) ManagesLocalPasswords() bool { return true }

// isUndefinedTable reports a missing relation, which lets the provider run
// against a schema that predates tenant memberships.
func isUndefinedTable(err error) bool {
	var pgErr pgdriver.Error
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Field('C') == "42P01"
}

type directoryQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Only the complete absence of tenancy tables enables the standalone default.
func standaloneDirectory(ctx context.Context, db directoryQuerier, withTenancy bool) (bool, error) {
	if withTenancy {
		return false, nil
	}
	var tenants, memberships bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('tenants') IS NOT NULL,
		to_regclass('tenant_memberships') IS NOT NULL`).Scan(&tenants, &memberships); err != nil {
		return false, fmt.Errorf("inspect tenancy schema: %w", err)
	}
	if tenants != memberships {
		return false, errors.New("incomplete tenancy schema")
	}
	return !tenants, nil
}

func initialTenants(standalone bool) []string {
	if standalone {
		return []string{tenant.DefaultID}
	}
	return []string{}
}

func platformOperator(user *User) bool {
	return user.Role == "admin" || user.ID == ReservedAdminUserID
}

func (p *DatabaseUserSystemProvider) attachTenants(ctx context.Context, user *User) error {
	if platformOperator(user) {
		user.TenantIDs = []string{}
		return nil
	}
	standalone, err := standaloneDirectory(ctx, p.db, p.withTenancy)
	if err != nil {
		return err
	}
	user.TenantIDs = initialTenants(standalone)
	if standalone {
		return nil
	}
	rows, err := p.db.QueryContext(ctx, `SELECT tenant_id FROM tenant_memberships
		WHERE subject_id = $1 AND subject_type='User' AND status = $2 ORDER BY created_at, id`, user.ID, UserStatusActive)
	if err != nil {
		return fmt.Errorf("list user tenants: %w", err)
	}
	defer func() { _ = rows.Close() }() // Release on an early scan error.
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("read user tenant: %w", err)
		}
		user.TenantIDs = append(user.TenantIDs, id)
	}
	return rows.Err()
}

var errUserDatabaseUnavailable = errors.New("user database is not configured")

// IsUserDatabaseUnavailable reports whether err means the provider has no user
// store wired in, which callers surface as a service-unavailable error rather
// than an invalid request.
func IsUserDatabaseUnavailable(err error) bool {
	return errors.Is(err, errUserDatabaseUnavailable)
}

// scanner is satisfied by both *sql.Row and *sql.Rows.
type scanner interface {
	Scan(...any) error
}

func scanUser(source scanner, extra ...any) (User, error) {
	var user User
	var displayName sql.NullString
	columns := []any{&user.ID, &user.Username, &displayName, &user.Role, &user.UsernameChangedAt}
	if err := source.Scan(append(columns, extra...)...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, err
		}
		return User{}, fmt.Errorf("read user: %w", err)
	}
	user.DisplayName = displayName.String
	return user, nil
}
