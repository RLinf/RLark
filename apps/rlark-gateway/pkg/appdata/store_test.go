package appdata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/uptrace/bun/driver/pgdriver"
	corev1 "k8s.io/api/core/v1"
)

// Each integration test owns a unique schema; no pre-existing table is modified.
func postgresStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("RLARK_GATEWAY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RLARK_GATEWAY_TEST_DB_DSN to run PostgreSQL migration tests")
	}
	admin := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	schema := "gateway_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := admin.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(errors.Join(err, admin.Close()))
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn), pgdriver.WithConnParams(map[string]any{"search_path": schema})))
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Error(err)
		}
		if err := admin.Close(); err != nil {
			t.Error(err)
		}
	})
	return &Store{db: db}
}

func TestManagedRuntimeVerifiesWithoutSchemaPrivileges(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	if err := s.VerifyInitialized(ctx); err == nil {
		t.Fatal("uninitialized store accepted")
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema=current_schema()`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("verification changed schema: count=%d error=%v", count, err)
	}
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) { return legacyFixture(t), nil }); err != nil {
		t.Fatal(err)
	}
	var schema string
	if err := s.db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	role := "gateway_runtime_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	password := "test-only-secret"
	if _, err := s.db.ExecContext(ctx, `CREATE ROLE `+role+` LOGIN PASSWORD '`+password+`'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, query := range []string{`REVOKE ALL ON ALL TABLES IN SCHEMA ` + schema + ` FROM ` + role, `REVOKE ALL ON SCHEMA ` + schema + ` FROM ` + role, `DROP ROLE ` + role} {
			if _, err := s.db.ExecContext(context.Background(), query); err != nil {
				t.Error(err)
			}
		}
	})
	for _, query := range []string{`GRANT USAGE ON SCHEMA ` + schema + ` TO ` + role, `GRANT SELECT,INSERT,UPDATE,DELETE ON ALL TABLES IN SCHEMA ` + schema + ` TO ` + role} {
		if _, err := s.db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	u, err := url.Parse(os.Getenv("RLARK_GATEWAY_TEST_DB_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(role, password)
	runtime := &Store{db: sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(u.String()), pgdriver.WithConnParams(map[string]any{"search_path": schema})))}
	defer func() { _ = runtime.Close() }()
	if err := runtime.VerifyInitialized(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.db.ExecContext(ctx, `CREATE TABLE forbidden_runtime_ddl(id integer)`); err == nil {
		t.Fatal("runtime has schema creation permission")
	}
	_, revision, err := runtime.LoadSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.SaveSettings(ctx, json.RawMessage(`{"ssh":{"jumpHost":"runtime.example"}}`), revision); err != nil {
		t.Fatal(err)
	}
	if err := runtime.HealthCheck(ctx); err != nil {
		t.Fatal(err)
	}
}

func legacyFixture(t *testing.T) LegacyData {
	t.Helper()
	users, err := access.ImportSecretCredentials(context.Background(), &corev1.Secret{Data: map[string][]byte{common.UIAuthAdminPasswordKey: []byte("admin-password"), common.UIAuthUserPasswordKey: []byte("old-password")}})
	if err != nil {
		t.Fatal(err)
	}
	return LegacyData{Settings: json.RawMessage(`{"ssh":{"jumpHost":"old.example.com"},"log":{"backend":"none"}}`), PasswordHashes: map[string]string{"admin": users[0].PasswordHash, "user": users[1].PasswordHash}}
}

func TestPostgresImportRestartAndSettingsConflict(t *testing.T) {
	s := postgresStore(t)
	legacy := legacyFixture(t)
	load := func(context.Context) (LegacyData, error) { return legacy, nil }
	if err := s.Initialize(context.Background(), load); err != nil {
		t.Fatal(err)
	}
	raw, rev, err := s.LoadSettings(context.Background())
	if err != nil || !strings.Contains(string(raw), "old.example.com") {
		t.Fatalf("legacy settings lost: %s %d %v", raw, rev, err)
	}
	updated := json.RawMessage(`{"ssh":{"jumpHost":"new.example.com"},"log":{"backend":"none"}}`)
	if err := s.SaveSettings(context.Background(), updated, rev); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSettings(context.Background(), legacy.Settings, rev); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update accepted: %v", err)
	}
	if err := s.Initialize(context.Background(), func(context.Context) (LegacyData, error) {
		t.Error("restart re-read stale Secrets")
		return LegacyData{}, errors.New("Secret unavailable")
	}); err != nil {
		t.Fatal(err)
	}
	raw, rev, err = s.LoadSettings(context.Background())
	if err != nil || !strings.Contains(string(raw), "new.example.com") {
		t.Fatalf("restart overwrote database changes: %s %d %v", raw, rev, err)
	}
	users, err := s.ListCredentials(context.Background())
	if err != nil || len(users) != 2 {
		t.Fatalf("read fixed accounts: count=%d err=%v", len(users), err)
	}
	if users[0].ID != "u-admin" || users[0].Username != "admin" ||
		users[1].ID != "u-user" || users[1].Username != "user" {
		t.Fatal("import did not preserve usernames and stable directory IDs")
	}
	if len(users[0].TenantIDs) != 0 || len(users[1].TenantIDs) != 1 || users[1].TenantIDs[0] != "default" {
		t.Fatal("unexpected restored tenant assignments")
	}
	if _, err := access.NewDatabaseUserProvider(s).Authenticate(context.Background(), "user", "old-password"); err != nil {
		t.Fatal("legacy password no longer authenticates")
	}
	var coreTables int
	if err := s.db.QueryRowContext(context.Background(), `SELECT count(*) FROM information_schema.tables WHERE table_schema=current_schema() AND table_name IN ('jobs','latest_jobs','ssh_user_keys','revoked_certificates')`).Scan(&coreTables); err != nil || coreTables != 0 {
		t.Fatalf("Gateway created core tables: %d %v", coreTables, err)
	}
}

func TestPostgresFailedImportRollsBackAndRecovers(t *testing.T) {
	s := postgresStore(t)
	legacy := legacyFixture(t)
	broken := legacy
	broken.PasswordHashes = map[string]string{"user": legacy.PasswordHashes["user"]}
	if err := s.Initialize(context.Background(), func(context.Context) (LegacyData, error) { return broken, nil }); err == nil {
		t.Fatal("missing fixed-account password accepted")
	}
	var table sql.NullString
	if err := s.db.QueryRowContext(context.Background(), `SELECT to_regclass('rlark_gateway_settings')::text`).Scan(&table); err != nil || table.Valid {
		t.Fatalf("failed initialization left partial data: %v %v", table, err)
	}
	if err := s.Initialize(context.Background(), func(context.Context) (LegacyData, error) { return legacy, nil }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) { return legacy, nil }); err == nil {
		t.Fatal("cancelled initialization succeeded")
	}
	if _, _, err := s.LoadSettings(ctx); err == nil {
		t.Fatal("cancelled read succeeded")
	}
	if err := s.SaveSettings(context.Background(), json.RawMessage(`null`), 1); err == nil {
		t.Fatal("null replaced application settings")
	}
}

func TestPostgresConcurrentInitializationAndOwnership(t *testing.T) {
	s := postgresStore(t)
	legacy := legacyFixture(t)
	var loads atomic.Int32
	load := func(context.Context) (LegacyData, error) { loads.Add(1); return legacy, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Initialize(ctx, load); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if loads.Load() != 1 {
		t.Fatalf("legacy data imported %d times", loads.Load())
	}
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) {
		t.Error("existing table read legacy data")
		return LegacyData{}, errors.New("unavailable")
	}); err != nil {
		t.Fatal(err)
	}
	if loads.Load() != 1 {
		t.Fatal("ownership conflict invoked legacy loader")
	}
	raw, _, err := s.LoadSettings(ctx)
	if err != nil || !strings.Contains(string(raw), "old.example.com") {
		t.Fatal("ownership conflict changed data")
	}
}

func TestPostgresSettingsAreLeafKVAndCredentialsStayPrivate(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	legacy := legacyFixture(t)
	legacy.Settings = json.RawMessage(`{"ssh":{"jumpHost":"old.example.com"},"custom":{"enabled":true,"count":9007199254740993,"targets":["a","b"],"empty":{},"nullable":null}}`)
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) { return legacy, nil }); err != nil {
		t.Fatal(err)
	}
	var tables []string
	rows, err := s.db.QueryContext(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema=current_schema() ORDER BY table_name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(errors.Join(err, rows.Close()))
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(errors.Join(err, rows.Close()))
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	want := []string{"rlark_gateway_settings", "user_credentials", "users"}
	if !slices.Equal(tables, want) {
		t.Fatalf("unexpected schema: got %v want %v", tables, want)
	}
	var value string
	if err := s.db.QueryRowContext(ctx, `SELECT value #>> '{}' FROM rlark_gateway_settings WHERE key='ssh.jumpHost'`).Scan(&value); err != nil || value != "old.example.com" {
		t.Fatalf("leaf setting: %s %v", value, err)
	}
	raw, revision, err := s.LoadSettings(ctx)
	if err != nil || strings.Contains(string(raw), "auth") || strings.Contains(string(raw), "bcrypt") || !strings.Contains(string(raw), "9007199254740993") {
		t.Fatalf("public settings leaked or lost data: %s %v", raw, err)
	}
	if err := s.SaveSettings(ctx, json.RawMessage(`{"ssh":{"jumpHost":"new.example.com"}}`), revision); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSettings(ctx, json.RawMessage(`{"auth":{"admin":{"passwordHash":"injected"}}}`), revision); err == nil {
		t.Fatal("reserved auth setting accepted")
	}
	credentials, err := s.ListCredentials(ctx)
	if err != nil || credentials[0].PasswordHash != legacy.PasswordHashes["admin"] || credentials[1].PasswordHash != legacy.PasswordHashes["user"] {
		t.Fatal("settings update changed passwords", err)
	}
	if _, err := access.NewDatabaseUserProvider(s).Authenticate(ctx, "admin", "admin-password"); err != nil {
		t.Fatal(err)
	}
	var removed bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM rlark_gateway_settings WHERE key LIKE 'custom.%')`).Scan(&removed); err != nil || removed {
		t.Fatal("removed settings retained", err)
	}
}

func TestPostgresExistingEmptyTableDoesNotImportAndMissingPasswordsFailClosed(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE rlark_gateway_settings (key text PRIMARY KEY,value jsonb NOT NULL,revision bigint NOT NULL DEFAULT 1)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) {
		t.Error("existing empty table called loader")
		return LegacyData{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.VerifyInitialized(ctx); err == nil {
		t.Fatal("missing password settings accepted")
	}
	if _, err := access.NewDatabaseUserProvider(s).Authenticate(ctx, "admin", "anything"); err == nil {
		t.Fatal("missing passwords authenticated")
	}
}

// TestPostgresIdentitySchemaIsAddedToAnExistingSettingsTable covers the
// upgrade path: a deployment initialized before the database user system has
// the settings table and stored password rows but no identity tables. The next
// start must create the identity tables and seed them from the stored hashes
// without invoking the legacy loader again.
func TestPostgresIdentitySchemaIsAddedToAnExistingSettingsTable(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	legacy := legacyFixture(t)
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) { return legacy, nil }); err != nil {
		t.Fatal(err)
	}
	// Model the older schema by dropping the tables the upgrade has to recreate.
	for _, statement := range []string{`DROP TABLE user_credentials`, `DROP TABLE users`} {
		if _, err := s.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) {
		t.Error("existing settings table called loader")
		return LegacyData{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	var users, credentials int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil || users != 2 {
		t.Fatalf("seeded users: %d %v", users, err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM user_credentials`).Scan(&credentials); err != nil || credentials != 2 {
		t.Fatalf("seeded credentials: %d %v", credentials, err)
	}
	provider := access.NewDatabaseUserSystemProvider(s.db)
	if _, err := provider.Authenticate(ctx, "admin", "admin-password"); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Authenticate(ctx, "user", "old-password"); err != nil {
		t.Fatal(err)
	}
	// A second start must be idempotent and must not duplicate identities.
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) { return LegacyData{}, nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil || users != 2 {
		t.Fatalf("restart changed users: %d %v", users, err)
	}
}

func TestPostgresLegacyReadFailureRollsBackAndRetries(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	failure := errors.New("legacy unavailable")
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) { return LegacyData{}, failure }); !errors.Is(err, failure) {
		t.Fatal("error chain lost", err)
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT to_regclass('rlark_gateway_settings') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatal("failed import left table", err)
	}
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) { return legacyFixture(t), nil }); err != nil {
		t.Fatal(err)
	}
}

func TestFlattenSettingsRejectsAmbiguousKeys(t *testing.T) {
	for _, raw := range []string{`null`, `[]`, `{"auth":{}}`, `{"ssh.jumpHost":"x"}`, `{"ssh":{"":"x"}}`} {
		if _, err := flattenSettings(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	values, err := flattenSettings(json.RawMessage(`{"ssh": { "jumpHost":"x" },"custom":{"object":{},"list":[{"x":1}]}}`))
	if err != nil || len(values) != 3 || string(values["ssh.jumpHost"]) != `"x"` {
		t.Fatalf("flatten: %v %v", values, err)
	}
}

func TestPostgresConcurrentSettingsWritesRejectStaleSnapshot(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	if err := s.Initialize(ctx, func(context.Context) (LegacyData, error) { return legacyFixture(t), nil }); err != nil {
		t.Fatal(err)
	}
	_, revision, err := s.LoadSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var saved, conflicts atomic.Int32
	var wg sync.WaitGroup
	for _, data := range []string{`{"ssh":{"jumpHost":"one"}}`, `{"ssh":{"jumpHost":"two"}}`} {
		wg.Add(1)
		go func(data string) {
			defer wg.Done()
			err := s.SaveSettings(ctx, json.RawMessage(data), revision)
			switch {
			case err == nil:
				saved.Add(1)
			case errors.Is(err, ErrConflict):
				conflicts.Add(1)
			default:
				t.Error(err)
			}
		}(data)
	}
	wg.Wait()
	if saved.Load() != 1 || conflicts.Load() != 1 {
		t.Fatalf("saved=%d conflicts=%d", saved.Load(), conflicts.Load())
	}
	_, fresh, err := s.LoadSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSettings(ctx, json.RawMessage(`{"ssh":{"jumpHost":"recovered"}}`), fresh); err != nil {
		t.Fatal(err)
	}
}
