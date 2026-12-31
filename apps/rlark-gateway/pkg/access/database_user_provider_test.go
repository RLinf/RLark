package access

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/directoryschema"
	gwtenant "github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/uptrace/bun/driver/pgdriver"
)

// isolatedProvider creates a provider over a private schema so the tests never
// read or mutate a shared users table.
func isolatedProvider(t *testing.T) *DatabaseUserSystemProvider {
	t.Helper()
	dsn := os.Getenv("RLARK_GATEWAY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RLARK_GATEWAY_TEST_DB_DSN to run PostgreSQL user directory tests")
	}
	admin := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	schema := "gateway_users_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(context.Background(), `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(errors.Join(err, admin.Close()))
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn), pgdriver.WithConnParams(map[string]any{"search_path": schema})))
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if _, err := admin.ExecContext(context.Background(), `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Error(err)
		}
		if err := admin.Close(); err != nil {
			t.Error(err)
		}
	})
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := directoryschema.CreateStandalone(t.Context(), tx); err != nil {
		t.Fatal(errors.Join(err, tx.Rollback()))
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return NewDatabaseUserSystemProvider(db)
}

// insertAccount writes one directory row and, when hash is non-empty, its
// credential row. An empty hash models an account authenticated externally.
func insertAccount(t *testing.T, p *DatabaseUserSystemProvider, id, username, role, status, hash string) {
	t.Helper()
	if _, err := p.db.ExecContext(context.Background(), `INSERT INTO users(id,username,display_name,platform_role,status,created_at,updated_at) VALUES($1,$2,$3,$4,$5,now(),now())`, id, username, strings.ToUpper(username[:1])+username[1:], role, status); err != nil {
		t.Fatal(err)
	}
	if hash == "" {
		return
	}
	if _, err := p.db.ExecContext(context.Background(), `INSERT INTO user_credentials(subject_id,password_hash,updated_at) VALUES($1,$2,now())`, id, hash); err != nil {
		t.Fatal(err)
	}
}

func hashPassword(t *testing.T, password string) string {
	t.Helper()
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// TestDatabaseUserSystemProviderFailsClosedWithoutConnection proves that a
// provider built without a pool reports an infrastructure failure instead of
// accepting or panicking.
func TestDatabaseUserSystemProviderFailsClosedWithoutConnection(t *testing.T) {
	provider := NewDatabaseUserSystemProvider(nil)
	ctx := context.Background()
	if _, err := provider.List(ctx); !errors.Is(err, errUserDatabaseUnavailable) {
		t.Fatalf("List error = %v", err)
	}
	if _, err := provider.Get(ctx, ReservedAdminUserID); !errors.Is(err, errUserDatabaseUnavailable) {
		t.Fatalf("Get error = %v", err)
	}
	if _, err := provider.Authenticate(ctx, "admin", "anything"); !errors.Is(err, errUserDatabaseUnavailable) {
		t.Fatalf("Authenticate error = %v", err)
	}
}

func TestDatabaseUserSystemProviderAuthenticate(t *testing.T) {
	provider := isolatedProvider(t)
	ctx := context.Background()
	insertAccount(t, provider, ReservedAdminUserID, "admin", "admin", UserStatusActive, hashPassword(t, "LegacyA1?"))
	insertAccount(t, provider, ReservedUserUserID, "user", "user", UserStatusActive, hashPassword(t, "user-password"))
	insertAccount(t, provider, "u-disabled", "disabled", "user", "Disabled", hashPassword(t, "disabled-password"))
	insertAccount(t, provider, "u-external", "external", "user", UserStatusActive, "")

	if _, err := provider.db.ExecContext(ctx, "UPDATE user_credentials SET must_change_password = true WHERE subject_id = $1", ReservedAdminUserID); err != nil {
		t.Fatal(err)
	}
	user, err := provider.Authenticate(ctx, "admin", "LegacyA1?")
	if err != nil {
		t.Fatal(err)
	}
	if !user.MustChangePassword {
		t.Fatal("temporary credential lost its change requirement")
	}
	if user.ID != ReservedAdminUserID || user.Username != "admin" || user.Role != "admin" || user.DisplayName != "Admin" {
		t.Fatalf("unexpected identity: %+v", user)
	}
	if user.TenantIDs == nil || len(user.TenantIDs) != 0 {
		t.Fatalf("platform operator tenants = %v, want an empty array", user.TenantIDs)
	}

	// Every rejection must be indistinguishable from a wrong password so the
	// login response cannot be used to enumerate accounts.
	for _, testCase := range []struct {
		name     string
		username string
		password string
	}{
		{"wrong password", "admin", "wrong-password"},
		{"empty password", "admin", ""},
		{"unknown account", "nobody", "LegacyA1?"},
		{"disabled account", "disabled", "disabled-password"},
		{"account without local credential", "external", "external-password"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := provider.Authenticate(ctx, testCase.username, testCase.password); !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("error = %v, want ErrInvalidCredentials", err)
			}
		})
	}
}

// TestDatabaseUserSystemProviderRejectsForeignHashFormat proves that a hash
// written in another scheme is refused rather than compared with the wrong
// algorithm.
func TestDatabaseUserSystemProviderRejectsForeignHashFormat(t *testing.T) {
	provider := isolatedProvider(t)
	ctx := context.Background()
	insertAccount(t, provider, ReservedAdminUserID, "admin", "admin", UserStatusActive, "$2a$10$abcdefghijklmnopqrstuv")
	if _, err := provider.Authenticate(ctx, "admin", "admin-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("error = %v, want ErrInvalidCredentials", err)
	}
}

func TestDatabaseUserSystemProviderListAndGet(t *testing.T) {
	provider := isolatedProvider(t)
	// Model the older standalone schema before tenant-specific account fields.
	if _, err := provider.db.ExecContext(t.Context(), `ALTER TABLE users DROP COLUMN login_tenant_id, DROP COLUMN username_changed_at`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertAccount(t, provider, ReservedUserUserID, "user", "user", UserStatusActive, hashPassword(t, "user-password"))
	insertAccount(t, provider, ReservedAdminUserID, "admin", "admin", UserStatusActive, hashPassword(t, "admin-password"))
	insertAccount(t, provider, "u-disabled", "disabled", "user", "Disabled", "")

	users, err := provider.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 {
		t.Fatalf("expected only active accounts, got %d", len(users))
	}
	// The list is ordered by username so pagination and UI rendering are stable.
	if users[0].Username != "admin" || users[1].Username != "user" {
		t.Fatalf("unexpected order: %v", []string{users[0].Username, users[1].Username})
	}
	if got := users[0].TenantIDs; got == nil || len(got) != 0 {
		t.Fatalf("operator tenants = %v, want an empty array", got)
	}
	if got := users[1].TenantIDs; len(got) != 1 || got[0] != tenant.DefaultID {
		t.Fatalf("user tenants = %v, want [default]", got)
	}

	found, err := provider.Get(ctx, ReservedAdminUserID)
	if err != nil {
		t.Fatal(err)
	}
	if found.Username != "admin" || found.Role != "admin" {
		t.Fatalf("unexpected identity: %+v", *found)
	}

	// A directory row whose status is not active must not resolve, because the
	// tenant scope is derived from the returned identity.
	if _, err := provider.Get(ctx, "u-disabled"); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("disabled account resolved: %v", err)
	}
	if _, err := provider.Get(ctx, "u-missing"); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("missing account resolved: %v", err)
	}
}

func TestDatabaseUserSystemProviderTenantMemberships(t *testing.T) {
	provider := isolatedProvider(t)
	ctx := context.Background()
	if _, err := provider.db.ExecContext(ctx, `CREATE TABLE tenants (id VARCHAR PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.db.ExecContext(ctx, `CREATE TABLE tenant_memberships (id VARCHAR PRIMARY KEY, subject_type VARCHAR DEFAULT 'User', tenant_id VARCHAR NOT NULL, subject_id VARCHAR NOT NULL, status VARCHAR NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	insertAccount(t, provider, ReservedUserUserID, "user", "user", UserStatusActive, hashPassword(t, "user-password"))
	insertAccount(t, provider, "u-lonely", "lonely", "user", UserStatusActive, hashPassword(t, "lonely-password"))
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO tenant_memberships(id,tenant_id,subject_id,status) VALUES($1,$2,$3,$4)`, []any{"m1", tenant.DefaultID, ReservedUserUserID, UserStatusActive}},
		{`INSERT INTO tenant_memberships(id,tenant_id,subject_id,status) VALUES($1,$2,$3,$4)`, []any{"m2", "te-tenant-b", ReservedUserUserID, UserStatusActive}},
		{`INSERT INTO tenant_memberships(id,tenant_id,subject_id,status) VALUES($1,$2,$3,$4)`, []any{"m3", "te-tenant-c", ReservedUserUserID, "Disabled"}},
	} {
		if _, err := provider.db.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}

	authenticated, err := provider.Authenticate(ctx, "user", "user-password")
	if err != nil {
		t.Fatal(err)
	}
	if len(authenticated.TenantIDs) != 2 || authenticated.TenantIDs[0] != tenant.DefaultID || authenticated.TenantIDs[1] != "te-tenant-b" {
		t.Fatalf("authenticated tenants = %v, want [default te-tenant-b]", authenticated.TenantIDs)
	}
	found, err := provider.Get(ctx, ReservedUserUserID)
	if err != nil {
		t.Fatal(err)
	}
	if len(found.TenantIDs) != 2 || found.TenantIDs[1] != "te-tenant-b" {
		t.Fatalf("get tenants = %v, want [default te-tenant-b]", found.TenantIDs)
	}
	users, err := provider.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		switch u.Username {
		case "user":
			if len(u.TenantIDs) != 2 || u.TenantIDs[1] != "te-tenant-b" {
				t.Fatalf("list tenants for user = %v", u.TenantIDs)
			}
		case "lonely":
			if u.TenantIDs == nil || len(u.TenantIDs) != 0 {
				t.Fatalf("account without membership has unexpected tenants: %v", u.TenantIDs)
			}
		}
	}
}

// A legacy owner row can survive until the tenancy schema migration runs.
func TestDatabaseUserSystemProviderOperatorIgnoresLegacyMembership(t *testing.T) {
	provider := isolatedProvider(t)
	ctx := context.Background()
	if _, err := provider.db.ExecContext(ctx, `CREATE TABLE tenants (id VARCHAR PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.db.ExecContext(ctx, `CREATE TABLE tenant_memberships (id VARCHAR PRIMARY KEY, subject_type VARCHAR DEFAULT 'User', tenant_id VARCHAR, subject_id VARCHAR, status VARCHAR, created_at TIMESTAMPTZ DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	insertAccount(t, provider, ReservedAdminUserID, "admin", "admin", UserStatusActive, hashPassword(t, "admin-password"))
	if _, err := provider.db.ExecContext(ctx, `INSERT INTO tenant_memberships(id,tenant_id,subject_id,status) VALUES ('m1',$1,$2,$3)`, tenant.DefaultID, ReservedAdminUserID, UserStatusActive); err != nil {
		t.Fatal(err)
	}
	operator, err := provider.Authenticate(ctx, "admin", "admin-password")
	if err != nil {
		t.Fatal(err)
	}
	profile, err := provider.Get(ctx, operator.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []*User{operator, profile} {
		if view.Role != "admin" || view.TenantIDs == nil || len(view.TenantIDs) != 0 {
			t.Fatalf("operator profile = %+v, want platform admin with no tenant memberships", view)
		}
	}
}

func TestDatabaseUserSystemProviderCreateUser(t *testing.T) {
	provider := isolatedProvider(t)
	ctx := context.Background()

	created, err := provider.CreateUser(ctx, "alice_1", "", "Passw0rd!")
	if err != nil {
		t.Fatal(err)
	}
	if err := gwtenant.ValidateID(gwtenant.UserIDPrefix, created.ID); err != nil || created.ID == ReservedAdminUserID || created.ID == ReservedUserUserID {
		t.Fatalf("unexpected generated user ID %q: %v", created.ID, err)
	}
	if created.Username != "alice_1" || created.DisplayName != "alice_1" || created.Role != "user" {
		t.Fatalf("unexpected user: %+v", *created)
	}
	if len(created.TenantIDs) != 1 || created.TenantIDs[0] != tenant.DefaultID {
		t.Fatalf("unexpected tenants: %v", created.TenantIDs)
	}

	authenticated, err := provider.Authenticate(ctx, "alice_1", "Passw0rd!")
	if err != nil {
		t.Fatal(err)
	}
	if created.MustChangePassword || authenticated.MustChangePassword || authenticated.ID != created.ID || authenticated.Role != "user" {
		t.Fatalf("unexpected authenticated identity: %+v", *authenticated)
	}
	if err := provider.ChangeLocalPassword(ctx, created.ID, "Passw0rd!", "NewPassw0rd!"); err != nil {
		t.Fatal(err)
	}
	if u, err := provider.Authenticate(ctx, "alice_1", "NewPassw0rd!"); err != nil || u.MustChangePassword {
		t.Fatalf("changed password still restricted: %v", err)
	}
	if err := provider.ChangeLocalPassword(ctx, created.ID, "Passw0rd!", "OtherPassw0rd!"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("replaced credential accepted: %v", err)
	}
	if _, err := provider.Authenticate(ctx, "alice_1", "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password error = %v", err)
	}

	if _, err := provider.CreateUser(ctx, "alice_1", "", "Passw0rd!"); !errors.Is(err, ErrUserAlreadyExists) {
		t.Fatalf("duplicate error = %v, want ErrUserAlreadyExists", err)
	}
	if _, err := provider.CreateUser(ctx, "1alice", "", "Passw0rd!"); err == nil {
		t.Fatal("invalid username accepted")
	}
	if _, err := provider.CreateUser(ctx, "bob", "", "weak"); err == nil {
		t.Fatal("weak password accepted")
	}
}

func TestDatabaseUserSystemProviderDeleteUser(t *testing.T) {
	provider := isolatedProvider(t)
	ctx := context.Background()
	insertAccount(t, provider, ReservedAdminUserID, "admin", "admin", UserStatusActive, hashPassword(t, "admin-password"))
	insertAccount(t, provider, ReservedUserUserID, "user", "user", UserStatusActive, hashPassword(t, "user-password"))
	created, err := provider.CreateUser(ctx, "alice", "", "Passw0rd!")
	if err != nil {
		t.Fatal(err)
	}

	for _, reserved := range []string{"admin", "user"} {
		if err := provider.DeleteUser(ctx, reserved); !errors.Is(err, ErrReservedUser) {
			t.Fatalf("deleting %q error = %v, want ErrReservedUser", reserved, err)
		}
	}
	if err := provider.DeleteUser(ctx, "missing"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("deleting missing user error = %v, want ErrUserNotFound", err)
	}

	if err := provider.DeleteUser(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Authenticate(ctx, "alice", "Passw0rd!"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("deleted user authenticated: %v", err)
	}
	if _, err := provider.Get(ctx, created.ID); err == nil {
		t.Fatal("deleted user resolved")
	}
	users, err := provider.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if u.Username == "alice" {
			t.Fatalf("deleted user still listed: %+v", u)
		}
	}
	var credentialRows int
	if err := provider.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_credentials WHERE subject_id = $1`, created.ID).Scan(&credentialRows); err != nil {
		t.Fatal(err)
	}
	if credentialRows != 0 {
		t.Fatalf("credential row survived deletion: %d", credentialRows)
	}
	// Deleting an already deleted user must stay a not-found error rather than
	// reporting a successful deletion of someone else's row.
	if err := provider.DeleteUser(ctx, "alice"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("second delete error = %v, want ErrUserNotFound", err)
	}
}

func TestDatabaseUserSystemProviderFailsClosedWithoutConnectionAdminOps(t *testing.T) {
	provider := NewDatabaseUserSystemProvider(nil)
	ctx := context.Background()
	if _, err := provider.CreateUser(ctx, "alice", "", "Passw0rd!"); !errors.Is(err, errUserDatabaseUnavailable) {
		t.Fatalf("CreateUser error = %v", err)
	}
	if err := provider.DeleteUser(ctx, "alice"); !errors.Is(err, errUserDatabaseUnavailable) {
		t.Fatalf("DeleteUser error = %v", err)
	}
}

func TestDatabaseUserSystemQualifiedLogin(t *testing.T) {
	ctx := t.Context()
	provider := isolatedProvider(t)
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := provider.db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(qualifier, password, wantID, wantTenant string) {
		t.Helper()
		user, tenantID, err := provider.AuthenticateInTenant(ctx, "alice", qualifier, password)
		if wantID == "" {
			if !errors.Is(err, ErrInvalidCredentials) || user != nil || tenantID != "" {
				t.Fatalf("unexpected result for tenant %q: user=%v tenant=%q err=%v", qualifier, user, tenantID, err)
			}
			return
		}
		if err != nil || user == nil || user.ID != wantID || tenantID != wantTenant {
			t.Fatalf("tenant %q: user=%v tenant=%q err=%v", qualifier, user, tenantID, err)
		}
	}
	insertAccount(t, provider, "id-a", "alice", "user", UserStatusActive, hashPassword(t, "FirstPass1!"))
	check("default", "FirstPass1!", "id-a", "default")
	check("Default", "FirstPass1!", "id-a", "default")
	check("Other", "FirstPass1!", "", "")
	exec(`CREATE TABLE tenants(id VARCHAR PRIMARY KEY,display_name VARCHAR,status VARCHAR)`)
	if _, _, err := provider.AuthenticateInTenant(ctx, "alice", "Default", "FirstPass1!"); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("partial tenancy schema returned %v", err)
	}
	exec(`CREATE TABLE tenant_memberships(id VARCHAR PRIMARY KEY, subject_id VARCHAR, subject_type VARCHAR, tenant_id VARCHAR,status VARCHAR,created_at TIMESTAMPTZ DEFAULT now())`)
	exec(`INSERT INTO tenants VALUES ('te-a','North','Active'), ('te-b','South','Active'), ('te-empty','Empty','Active')`)
	exec(`INSERT INTO tenant_memberships(id,subject_id,subject_type,tenant_id,status) VALUES ('a','id-a','User','te-a','Active')`)
	// A legacy membership without its own login uses the global username.
	check("North", "FirstPass1!", "id-a", "te-a")
	check("te-a", "FirstPass1!", "id-a", "te-a")
	check("South", "FirstPass1!", "", "")
	check("default", "FirstPass1!", "", "")

	exec(`DROP INDEX idx_users_directory_username`)
	exec(`UPDATE users SET login_tenant_id='te-a' WHERE id='id-a'`)
	if _, err := provider.Authenticate(ctx, "alice", "FirstPass1!"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("home-scoped username authenticated without qualifier: %v", err)
	}
	exec(`CREATE UNIQUE INDEX scoped_usernames ON users(login_tenant_id,username) WHERE login_tenant_id IS NOT NULL`)
	exec(`CREATE UNIQUE INDEX global_usernames ON users(username) WHERE login_tenant_id IS NULL`)
	// Insert the scoped account in one statement, as provisioning does.
	exec(`INSERT INTO users(id,username,platform_role,status,login_tenant_id,created_at,updated_at) VALUES ('id-b','alice','user','Active','te-b',now(),now())`)
	exec(`INSERT INTO user_credentials(subject_id,password_hash,updated_at) VALUES ('id-b',$1,now())`, hashPassword(t, "SecondPass2!"))
	exec(`INSERT INTO tenant_memberships(id,subject_id,subject_type,tenant_id,status) VALUES ('b','id-b','User','te-b','Active')`)
	check("South", "SecondPass2!", "id-b", "te-b")
	check("te-a", "SecondPass2!", "", "")
	check("South", "FirstPass1!", "", "")
	for _, password := range []string{"FirstPass1!", "SecondPass2!"} {
		if _, err := provider.Authenticate(ctx, "alice", password); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("ambiguous bare login returned %v", err)
		}
	}
	if _, err := provider.CreateUser(ctx, "alice", "", "ThirdPass3!"); !errors.Is(err, ErrUserAlreadyExists) {
		t.Fatalf("create unqualified duplicate returned %v", err)
	}
	if err := provider.DeleteUser(ctx, "alice"); !errors.Is(err, ErrAmbiguousUsername) {
		t.Fatalf("delete ambiguous username returned %v", err)
	}
	if err := provider.ChangeLocalPassword(ctx, "id-b", "FirstPass1!", "ThirdPass3!"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("other subject's password accepted: %v", err)
	}
	if err := provider.ChangeLocalPassword(ctx, "id-b", "SecondPass2!", "ThirdPass3!"); err != nil {
		t.Fatal(err)
	}
	check("North", "FirstPass1!", "id-a", "te-a")
	check("South", "ThirdPass3!", "id-b", "te-b")
	check("South", "SecondPass2!", "", "")

	exec(`UPDATE tenant_memberships SET status='Disabled' WHERE id='b'`)
	check("South", "ThirdPass3!", "", "")
	exec(`UPDATE tenant_memberships SET tenant_id='te-empty',status='Active' WHERE id='b'`)
	check("Empty", "ThirdPass3!", "", "")
	exec(`UPDATE tenants SET display_name='North' WHERE id='te-empty'`)
	check("North", "FirstPass1!", "", "")
	check("te-a", "FirstPass1!", "id-a", "te-a")
	exec(`UPDATE tenants SET status='Deleted' WHERE id='te-a'`)
	check("te-a", "FirstPass1!", "", "")
}

func TestMembershipNameSelectsCredentialAndAmbiguousDeleteIsRejected(t *testing.T) {
	p := isolatedProvider(t)
	ctx := t.Context()
	for _, q := range []string{
		"CREATE TABLE tenants(id text PRIMARY KEY, display_name text, status text)",
		"INSERT INTO tenants VALUES ('te-a','North','Active'),('te-b','South','Active')",
		"CREATE TABLE tenant_memberships(id text PRIMARY KEY, tenant_id text, subject_type text, subject_id text, username text, status text, created_at timestamptz DEFAULT now())",
		"INSERT INTO tenant_memberships(id,tenant_id,subject_type,subject_id,username,status) VALUES ('m-a','te-a','User','id-a','alice','Active'),('m-b','te-b','User','id-b','alice','Active'),('m-c','te-b','User','id-a','alex','Active')",
	} {
		if _, err := p.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	insertAccount(t, p, "id-a", "alice", "user", UserStatusActive, hashPassword(t, "FirstPass1!"))
	insertAccount(t, p, "id-b", "account_1", "user", UserStatusActive, hashPassword(t, "SecondPass2!"))
	if err := p.DeleteUser(ctx, "alice"); !errors.Is(err, ErrAmbiguousUsername) {
		t.Fatalf("ambiguous delete: %v", err)
	}
	for _, c := range []struct{ name, tenant, password, id string }{
		{"alice", "North", "FirstPass1!", "id-a"}, {"alice", "South", "SecondPass2!", "id-b"},
		{"alex", "South", "FirstPass1!", "id-a"}, {"alice", "South", "FirstPass1!", ""},
		{"account_1", "South", "SecondPass2!", ""},
	} {
		u, _, err := p.AuthenticateInTenant(ctx, c.name, c.tenant, c.password)
		if c.id == "" {
			if !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("unexpected login %s@%s: %v", c.name, c.tenant, err)
			}
		} else if err != nil || u.ID != c.id {
			t.Fatalf("wrong account for %s@%s: %v %v", c.name, c.tenant, u, err)
		}
	}
	if err := p.DeleteUser(ctx, "alex"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("membership alias selected a directory deletion target: %v", err)
	}
	if _, _, err := p.AuthenticateInTenant(ctx, "alex", "South", "FirstPass1!"); err != nil {
		t.Fatalf("alias-only delete changed its account: %v", err)
	}
	if _, err := p.db.ExecContext(ctx, "UPDATE users SET login_tenant_id='te-a' WHERE id='id-a'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.AuthenticateInTenant(ctx, "alex", "South", "FirstPass1!"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("home-bound user signed in to a different tenant: %v", err)
	}
	if _, _, err := p.AuthenticateInTenant(ctx, "alice", "North", "FirstPass1!"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.AuthenticateInTenant(ctx, "alice", "South", "SecondPass2!"); err != nil {
		t.Fatal(err)
	}
}
