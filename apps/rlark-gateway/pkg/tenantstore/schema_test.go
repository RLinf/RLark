package tenantstore

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// testDatabase is the connection detail for the disposable container. It mirrors
// the application database defaults so the test exercises the same driver and
// DSN form the Gateway uses.
type testDatabase struct {
	host     string
	port     int
	database string
	user     string
	password string
}

func (c testDatabase) dsn() string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.user, c.password),
		Host:   net.JoinHostPort(c.host, strconv.Itoa(c.port)),
		Path:   "/" + c.database,
	}
	u.RawQuery = url.Values{"sslmode": {"disable"}}.Encode()
	return u.String()
}

// startTenancyTestDB starts a disposable PostgreSQL container through the docker
// CLI and returns a direct *sql.DB handle, so the package's own SQL is exercised
// without going through the application store. The container and the connection
// are torn down with the test. The CLI is driven directly so that no container
// framework enters the module dependency graph.
func startTenancyTestDB(t *testing.T) *sql.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping tenancy schema tests: they need Docker to run a real PostgreSQL container; rerun without -short")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatalf("the docker CLI is required to run the tenancy schema tests: %v", err)
	}

	image := os.Getenv("RLARK_TEST_POSTGRES_IMAGE")
	if image == "" {
		image = "postgres:16-alpine"
	}
	cfg := testDatabase{host: "127.0.0.1", database: "rlark", user: "rlark", password: "rlark"}
	out, err := exec.Command(docker, "run", "--detach", "--rm",
		"--publish", "127.0.0.1::5432",
		"--env", "POSTGRES_DB="+cfg.database,
		"--env", "POSTGRES_USER="+cfg.user,
		"--env", "POSTGRES_PASSWORD="+cfg.password,
		image,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("start postgres container (is Docker running?): %v: %s", err, out)
	}
	container := strings.TrimSpace(string(out))
	t.Cleanup(func() {
		if out, err := exec.Command(docker, "rm", "--force", "--volumes", container).CombinedOutput(); err != nil {
			t.Logf("remove postgres container %s: %v: %s", container, err, out)
		}
	})

	cfg.port = publishedPort(t, docker, container)
	return openWhenReady(t, cfg)
}

// publishedPort reports the host port docker published for PostgreSQL. The
// mapping can be momentarily absent right after the container starts, so it is
// polled rather than read once.
func publishedPort(t *testing.T, docker, container string) int {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		out, err := exec.Command(docker, "port", container, "5432/tcp").CombinedOutput()
		mapping := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
		if err == nil && mapping != "" {
			index := strings.LastIndex(mapping, ":")
			if index < 0 {
				t.Fatalf("unexpected docker port mapping %q", mapping)
			}
			port, err := strconv.Atoi(mapping[index+1:])
			if err != nil {
				t.Fatalf("parse docker port mapping %q: %v", mapping, err)
			}
			return port
		}
		if time.Now().After(deadline) {
			t.Fatalf("docker did not publish a host port for 5432/tcp: %v: %s", err, out)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// openWhenReady opens the database once PostgreSQL accepts connections. The
// container reports its port before the server finishes initializing, so the
// readiness check belongs to the caller rather than to docker.
func openWhenReady(t *testing.T, cfg testDatabase) *sql.DB {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	var lastErr error
	for {
		db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(cfg.dsn())))
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		lastErr = db.PingContext(ctx)
		cancel()
		if lastErr == nil {
			t.Cleanup(func() { _ = db.Close() })
			return db
		}
		_ = db.Close()
		if time.Now().After(deadline) {
			t.Fatalf("postgres did not accept connections: %v", lastErr)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestInitialize exercises the tenancy schema against a real PostgreSQL:
// idempotent re-runs, seed rows, the repaired indexes, and the exclusive-binding
// partial unique index. Every assertion talks to the database directly so the
// test does not depend on store code that is introduced later.
func TestInitialize(t *testing.T) {
	db := startTenancyTestDB(t)
	ctx := context.Background()

	if err := Initialize(ctx, db); err != nil {
		t.Fatalf("initialize tenancy schema: %v", err)
	}

	t.Run("Idempotent", func(t *testing.T) {
		// Repeated initialization preserves seed rows and operator configuration.
		if err := Initialize(ctx, db); err != nil {
			t.Fatalf("re-run initialization: %v", err)
		}
		var count int
		if err := db.QueryRowContext(ctx,
			`SELECT count(*) FROM tenant_memberships WHERE tenant_id = $1`, tenant.DefaultID,
		).Scan(&count); err != nil {
			t.Fatalf("count memberships: %v", err)
		}
		if count != 1 {
			t.Errorf("default tenant has %d memberships after re-running initialization, want 1 (only the regular account is a member)", count)
		}
	})

	t.Run("SeedData", func(t *testing.T) {
		var displayName, status, createdBy string
		if err := db.QueryRowContext(ctx,
			`SELECT display_name, status, created_by FROM tenants WHERE id = $1`, tenant.DefaultID,
		).Scan(&displayName, &status, &createdBy); err != nil {
			t.Fatalf("default tenant not seeded: %v", err)
		}
		if displayName != "Default" || status != string(tenant.StatusActive) || createdBy != tenant.ReservedAdminUserID {
			t.Errorf("default tenant seeded as DisplayName=%q Status=%q CreatedBy=%q, want Default/%s/%s",
				displayName, status, createdBy, tenant.StatusActive, tenant.ReservedAdminUserID)
		}

		for subjectID, wantPlatformRole := range map[string]string{
			tenant.ReservedAdminUserID: "admin", tenant.ReservedUserUserID: "user",
		} {
			var role string
			if err := db.QueryRowContext(ctx, "SELECT platform_role FROM users WHERE id = $1", subjectID).Scan(&role); err != nil || role != wantPlatformRole {
				t.Fatalf("account %s: role %q, err %v", subjectID, role, err)
			}
		}
		var roles, memberStatus string
		if err := db.QueryRowContext(ctx,
			"SELECT array_to_string(roles, ','), status FROM tenant_memberships WHERE tenant_id=$1 AND subject_id=$2",
			tenant.DefaultID, tenant.ReservedUserUserID).Scan(&roles, &memberStatus); err != nil || roles != tenant.RoleMember || memberStatus != "Active" {
			t.Fatalf("seeded ordinary membership: roles %q, status %q, err %v", roles, memberStatus, err)
		}
	})

	t.Run("UpgradeSeedMembership", func(t *testing.T) {
		// Simulate the old seed as well as independent operator configuration.
		for _, query := range []string{
			`INSERT INTO tenant_memberships (id,tenant_id,subject_id,subject_type,roles,status,created_at,updated_at)
			 VALUES ('legacy-operator','default','u-admin','User',ARRAY['TenantOwner'],'Active',now(),now()),
			        ('custom-owner','default','u-other','User',ARRAY['TenantOwner'],'Active',now(),now())`,
			`INSERT INTO user_credentials (subject_id,password_hash,updated_at) VALUES ('u-admin','opaque-test-hash',now())`,
			`INSERT INTO tenant_events (tenant_id,type,actor,occurred_at) VALUES ('default','Updated','u-admin',now())`,
		} {
			if _, err := db.ExecContext(ctx, query); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < 2; i++ {
			if err := Initialize(ctx, db); err != nil {
				t.Fatal(err)
			}
		}
		var valid bool
		err := db.QueryRowContext(ctx, `SELECT
			NOT EXISTS(SELECT FROM tenant_memberships WHERE id='legacy-operator') AND
			EXISTS(SELECT FROM tenant_memberships WHERE id='custom-owner' AND roles=ARRAY['TenantOwner']::varchar[]) AND
			EXISTS(SELECT FROM tenant_memberships WHERE tenant_id='default' AND subject_id='u-user' AND roles=ARRAY['Member']::varchar[]) AND
			EXISTS(SELECT FROM users WHERE id='u-admin' AND platform_role='admin') AND
			EXISTS(SELECT FROM user_credentials WHERE subject_id='u-admin' AND password_hash='opaque-test-hash') AND
			EXISTS(SELECT FROM tenant_events WHERE tenant_id='default' AND actor='u-admin')`).Scan(&valid)
		if err != nil || !valid {
			t.Fatalf("compatibility upgrade: %t %v", valid, err)
		}
	})

	t.Run("Indexes", func(t *testing.T) {
		for _, name := range []string{
			"idx_tenants_status", "idx_tenants_created_at",
			"idx_memberships_tenant_subject", "idx_memberships_subject", "idx_memberships_owner",
			"idx_tenant_events_tenant_time",
			"idx_usage_bindings_resource_tenant", "idx_usage_bindings_tenant", "idx_usage_bindings_exclusive",
		} {
			var exists bool
			if err := db.QueryRowContext(ctx,
				`SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname = current_schema() AND indexname = $1)`, name,
			).Scan(&exists); err != nil {
				t.Fatalf("check index %s: %v", name, err)
			}
			if !exists {
				t.Errorf("index %s is missing", name)
			}
		}
	})

	t.Run("ExclusiveBindingUniqueIndex", func(t *testing.T) {
		now := time.Now().UTC()
		insert := func(id, resourceKind, resourceName, tenantID, bindingType string) error {
			_, err := db.ExecContext(ctx,
				`INSERT INTO resource_usage_bindings (id, resource_kind, resource_name, tenant_id, binding_type, allowed_operations, created_at)
				 VALUES ($1, $2, $3, $4, $5, ARRAY['use']::text[], $6)`,
				id, resourceKind, resourceName, tenantID, bindingType, now,
			)
			return err
		}

		if err := insert("rub-test-1", "Domain", "domain-a", tenant.DefaultID, "exclusive"); err != nil {
			t.Fatalf("insert first exclusive binding: %v", err)
		}
		err := insert("rub-test-2", "Domain", "domain-a", "te-0123456789abcdef", "exclusive")
		if err == nil {
			t.Fatal("second exclusive binding for the same resource was accepted; idx_usage_bindings_exclusive is not enforced")
		}
		if !strings.Contains(err.Error(), "idx_usage_bindings_exclusive") {
			t.Errorf("conflict error does not reference the partial unique index: %v", err)
		}

		// Shared bindings on the same resource for different tenants are outside
		// the partial index and must both be accepted.
		for i, tenantID := range []string{tenant.DefaultID, "te-0123456789abcdef"} {
			if err := insert(fmt.Sprintf("rub-test-shared-%d", i), "Node", "node-a", tenantID, "shared"); err != nil {
				t.Fatalf("insert shared binding for %s: %v", tenantID, err)
			}
		}
	})
}

func TestSchedulingReaderGrant(t *testing.T) {
	ctx := t.Context()
	db := startTenancyTestDB(t)
	for _, invalid := range []string{"public", "PUBLIC", "role, other", "reader\""} {
		if err := InitializeWithNodeReader(ctx, db, invalid); err == nil || !strings.Contains(err.Error(), "invalid node") {
			t.Fatalf("role %q: %v", invalid, err)
		}
	}
	if err := InitializeWithNodeReader(ctx, db, "reader"); err == nil {
		t.Fatal("grant to missing reader succeeded")
	}
	if _, err := db.ExecContext(ctx, "CREATE ROLE reader LOGIN"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := InitializeWithNodeReader(ctx, db, "reader"); err != nil {
			t.Fatal(err)
		}
		var read, write, base bool
		if err := db.QueryRowContext(ctx, `SELECT has_table_privilege('reader','rlark_node_scheduling_v1','SELECT'),
 has_table_privilege('reader','rlark_node_scheduling_v1','UPDATE'),
 has_table_privilege('reader','resource_usage_bindings','SELECT')`).Scan(&read, &write, &base); err != nil {
			t.Fatal(err)
		}
		if !read || write || base {
			t.Fatalf("view read=%v write=%v source read=%v", read, write, base)
		}
		if _, err := db.ExecContext(ctx, "REVOKE SELECT ON rlark_node_scheduling_v1 FROM reader"); err != nil {
			t.Fatal(err)
		}
	}
}

// Start from the scoped username layout used by existing tenant installations.
func TestUpgradeDuplicateDirectoryNames(t *testing.T) {
	ctx := t.Context()
	db := startTenancyTestDB(t)
	require.NoError(t, Initialize(ctx, db))
	for _, stmt := range []string{
		"ALTER TABLE tenant_memberships DROP COLUMN username",
		"DROP INDEX idx_users_directory_username",
		"CREATE UNIQUE INDEX idx_users_global_name ON users(username) WHERE login_tenant_id IS NULL",
		"CREATE UNIQUE INDEX idx_users_tenant_name ON users(login_tenant_id,username) WHERE login_tenant_id IS NOT NULL",
		`INSERT INTO tenants (id,display_name,status,created_by,created_at,updated_at) VALUES
			('teamA','A','Active','u-admin',now(),now()),('teamB','B','Active','u-admin',now(),now())`,
		`INSERT INTO users(id,username,login_tenant_id,platform_role,status,created_at,updated_at,username_changed_at) VALUES
			('u-a','teamlead','teamA','user','Active',now()-interval '1 day',now(),'2024-01-01Z'),
			('u-b','teamlead',NULL,'user','Active',now(),now(),NULL),
			('u-c','account_1',NULL,'user','Active',now(),now(),NULL)`,
		`INSERT INTO tenant_memberships(id,tenant_id,subject_id,subject_type,roles,status,created_at,updated_at) VALUES
			('ma','teamA','u-a','User',ARRAY['TenantOwner'],'Active',now(),now()),
			('mb','teamB','u-b','User',ARRAY['TenantOwner'],'Active',now(),now()),
			('orphan','teamA','external','User',ARRAY['Member'],'Active',now(),now())`,
		`INSERT INTO user_credentials(subject_id,password_hash,must_change_password,updated_at)
			VALUES ('u-a','hash-a',true,now()),('u-b','hash-b',false,now())`,
	} {
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}
	// Corrupt/ambiguous historical memberships cannot be silently assigned
	// a different login. Initialization must leave the old schema usable.
	_, err := db.ExecContext(ctx, `INSERT INTO tenant_memberships(id,tenant_id,subject_id,subject_type,roles,status,created_at,updated_at)
		VALUES ('conflict','teamA','u-b','User',ARRAY['Member'],'Active',now(),now())`)
	require.NoError(t, err)
	require.Error(t, Initialize(ctx, db))
	var untouched bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name='tenant_memberships' AND column_name='username')
		AND (SELECT count(*) FROM users WHERE username='teamlead')=2`).Scan(&untouched))
	require.True(t, untouched)
	_, err = db.ExecContext(ctx, "DELETE FROM tenant_memberships WHERE id='conflict'")
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, Initialize(ctx, db))
		var valid bool
		err := db.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM tenant_memberships WHERE id IN ('ma','mb') AND username='teamlead')=2 AND
			EXISTS(SELECT FROM users WHERE id='u-a' AND username='account_2' AND username_changed_at='2024-01-01Z') AND
			EXISTS(SELECT FROM users WHERE id='u-b' AND username='teamlead') AND
			EXISTS(SELECT FROM user_credentials WHERE subject_id='u-a' AND password_hash='hash-a' AND must_change_password) AND
			EXISTS(SELECT FROM user_credentials WHERE subject_id='u-b' AND password_hash='hash-b' AND NOT must_change_password) AND
			EXISTS(SELECT FROM tenant_memberships WHERE id='orphan' AND username IS NULL)`).Scan(&valid)
		require.NoError(t, err)
		require.True(t, valid)
	}
	_, err = db.ExecContext(ctx, "UPDATE users SET username='teamlead' WHERE id='u-a'")
	require.True(t, isUniqueViolation(err, "idx_users_directory_username"))
	_, err = db.ExecContext(ctx, "UPDATE tenant_memberships SET username='teamlead' WHERE id='orphan'")
	require.True(t, isUniqueViolation(err, "idx_memberships_tenant_username"))
}
func TestConfigureDomainPoolKeepsExistingAssignmentsAndScopesWriter(t *testing.T) {
	db := startTenancyTestDB(t)
	ctx := t.Context()
	if err := Initialize(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE ROLE domain_writer"); err != nil {
		t.Fatal(err)
	}
	for _, pool := range []string{"", "10.241.0.0/24", "10.241.0.0/23"} {
		if err := ConfigureDomainPool(ctx, db, pool, "domain_writer"); err != nil {
			t.Fatal(err)
		}
		if pool != "" {
			if _, err := db.ExecContext(ctx, "UPDATE domain_cidr_pool SET assigned_tenant_id='te-a' WHERE cidr='10.241.0.0/24' AND assigned_tenant_id IS NULL"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := ConfigureDomainPool(ctx, db, "10.241.0.0/23", "domain_writer"); err != nil {
		t.Fatal(err)
	}
	var slots, retained int
	if err := db.QueryRow("SELECT count(*),count(*) FILTER (WHERE assigned_tenant_id='te-a' AND cidr='10.241.0.0/24') FROM domain_cidr_pool").Scan(&slots, &retained); err != nil || slots != 2 || retained != 1 {
		t.Fatalf("seeded %d slots, retained %d reservations: %v", slots, retained, err)
	}
	var scoped bool
	if err := db.QueryRow(`SELECT has_column_privilege('domain_writer','tenants','settings','UPDATE')
		AND has_column_privilege('domain_writer','domain_cidr_pool','assigned_tenant_id','UPDATE')
		AND NOT has_column_privilege('domain_writer','tenants','status','UPDATE')
		AND NOT has_table_privilege('domain_writer','user_credentials','SELECT')`).Scan(&scoped); err != nil || !scoped {
		t.Fatalf("writer permissions: %v %v", scoped, err)
	}
	for _, bad := range []string{"10.241.0.1/24", "10.0.0.0/8", "::/64"} {
		if err := ConfigureDomainPool(ctx, db, bad, "domain_writer"); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if err := ConfigureDomainPool(ctx, db, "10.250.0.0/24", "missing_role"); err == nil {
		t.Fatal("missing role accepted")
	}
	if err := db.QueryRow("SELECT count(*) FROM domain_cidr_pool").Scan(&slots); err != nil || slots != 2 {
		t.Fatalf("failed configuration left %d slots: %v", slots, err)
	}
}
