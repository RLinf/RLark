package security

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	coredb "github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"github.com/uptrace/bun/migrate"
	"golang.org/x/crypto/ssh"
)

func postgresKeys(t *testing.T) *PostgresKeys {
	t.Helper()
	dsn := os.Getenv("RLARK_SECURITY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RLARK_SECURITY_TEST_DB_DSN for PostgreSQL security migration tests")
	}
	admin := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	schema := "security_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := admin.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(errors.Join(err, admin.Close()))
	}
	db := bun.NewDB(sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn), pgdriver.WithConnParams(map[string]any{"search_path": schema}))), pgdialect.New())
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
	return NewPostgresKeys(db)
}

// defaultKeyLoader models a pre-tenancy store with only the reserved default Secret.
func defaultKeyLoader(load func(context.Context) ([]Key, error)) func(context.Context, bool) (map[string][]Key, error) {
	return func(ctx context.Context, includeDefault bool) (map[string][]Key, error) {
		if !includeDefault {
			return nil, nil
		}
		keys, err := load(ctx)
		return map[string][]Key{"default": keys}, err
	}
}

func TestPostgresLegacyImportRestartAndStableDeletion(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	when := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE ssh_user_keys(id BIGSERIAL PRIMARY KEY, "user" VARCHAR NOT NULL, public_key VARCHAR NOT NULL, added_at TIMESTAMPTZ NOT NULL, last_used_at TIMESTAMPTZ, notes VARCHAR)`); err != nil {
		t.Fatal(err)
	}
	key := testKey(t) + " old-comment"
	if _, err := s.db.ExecContext(ctx, `INSERT INTO ssh_user_keys("user",public_key,added_at,notes) VALUES(?,?,?,?)`, "alice", key, when, "keep notes"); err != nil {
		t.Fatal(err)
	}
	load := func(context.Context) ([]Key, error) {
		t.Error("existing table must not read legacy data")
		return nil, errors.New("legacy unavailable")
	}
	if err := s.Initialize(ctx, defaultKeyLoader(load)); err != nil {
		t.Fatal(err)
	}
	keys, err := listKeys(s, ctx, "default", "alice")
	if err != nil || len(keys) != 1 || keys[0].ID != "sk-1" || keys[0].PublicKey != key || !strings.Contains(string(keys[0].ManagerConfig), "keep notes") || !keys[0].CreatedAt.Equal(when) {
		t.Fatalf("existing row overwritten: %v %v", keys, err)
	}
	parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	if id, err := s.Authenticate(ctx, "default", "alice", parsed); err != nil || id != "sk-1" {
		t.Fatalf("old comment broke authentication: %s %v", id, err)
	}
	if _, err := s.Create(ctx, "default", CreateKey{LoginName: "bob", PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(parsed))) + " other-comment"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("equivalent key accepted: %v", err)
	}
	if err := deleteLoginKey(s, ctx, "default", "alice", keys[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Initialize(ctx, defaultKeyLoader(load)); err != nil {
		t.Fatal(err)
	}
	newKey, err := s.Create(ctx, "default", CreateKey{LoginName: "alice", PublicKey: testKey(t)})
	if err != nil {
		t.Fatal(err)
	}
	if err := deleteLoginKey(s, ctx, "default", "alice", "sk-1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("old ID deleted replacement")
	}
	if err := deleteLoginKey(s, ctx, "default", "bob", newKey.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign owner deleted key")
	}
	if err := deleteLoginKey(s, ctx, "default", "alice", newKey.ID); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresCommentsSurviveImportAndCreate(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	imported := testKey(t) + " alice@laptop"
	if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) {
		return []Key{{LoginName: "alice", PublicKey: imported, CreatedAt: time.Now()}}, nil
	})); err != nil {
		t.Fatal(err)
	}
	created := testKey(t) + " bob@desktop"
	if _, err := s.Create(ctx, "default", CreateKey{LoginName: "bob", PublicKey: created}); err != nil {
		t.Fatal(err)
	}
	for user, raw := range map[string]string{"alice": imported, "bob": created} {
		keys, err := listKeys(s, ctx, "default", user)
		if err != nil || len(keys) != 1 || keys[0].PublicKey != raw {
			t.Fatalf("comment lost: %v %v", keys, err)
		}
		parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if id, err := s.Authenticate(ctx, "default", user, parsed); err != nil || id == "" {
			t.Fatalf("authentication failed: %s %v", id, err)
		}
	}
}

func TestPublicKeyResourcePaginationAndIdentity(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) { return nil, nil })); err != nil {
		t.Fatal(err)
	}
	first, err := s.Create(ctx, "default", CreateKey{LoginName: "alice", PublicKey: testKey(t), ManagerRef: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, "default", CreateKey{LoginName: "bob", PublicKey: testKey(t)}); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListPublicKeys(ctx, "default", "", 1, 0)
	if err != nil || page.Total != 2 || len(page.Items) != 1 || !page.HasMore || page.Items[0].ID != first.ID || page.Items[0].Status.Fingerprint == "" || page.Items[0].Status.KeyType == "" {
		t.Fatalf("page: %#v %v", page, err)
	}
	filtered, err := s.ListPublicKeys(ctx, "default", "bob", 10, 0)
	if err != nil || filtered.Total != 1 || filtered.Items[0].LoginName != "bob" {
		t.Fatalf("subject filter: %#v %v", filtered, err)
	}
	key, err := s.GetPublicKey(ctx, "default", first.ID)
	if err != nil || key.ManagerRef != "keep" {
		t.Fatalf("get: %#v %v", key, err)
	}
	if _, err := s.GetPublicKey(ctx, "default", "0"); !errors.Is(err, ErrInvalid) {
		t.Fatal("legacy index accepted by resource API")
	}
	if err := s.DeletePublicKey(ctx, "default", first.ID, first.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPublicKey(ctx, "default", first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted key remains")
	}
}

func TestPostgresMigrationConflictRollsBackAndRecovers(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	key := testKey(t)
	if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) {
		return []Key{{LoginName: "alice", PublicKey: key}, {LoginName: "bob", PublicKey: key}}, nil
	})); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate import accepted: %v", err)
	}
	var marker sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT to_regclass('ssh_user_keys')::text`).Scan(&marker); err != nil || marker.Valid {
		t.Fatal("failed import left table")
	}
	if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) {
		return []Key{{LoginName: "alice", PublicKey: key, CreatedAt: time.Now()}}, nil
	})); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresLegacyReadFailureRollsBackTableCreation(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	failure := errors.New("legacy source unavailable")
	if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) { return nil, failure })); !errors.Is(err, failure) {
		t.Fatalf("legacy read error lost: %v", err)
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT to_regclass('ssh_user_keys') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("failed read left a table: %v", err)
	}
	for _, name := range []string{"idx_ssh_user_keys_user_added_at", "idx_ssh_user_keys_added_at"} {
		if err := s.db.QueryRowContext(ctx, `SELECT to_regclass(?) IS NOT NULL`, name).Scan(&exists); err != nil || exists {
			t.Fatalf("failed import left index %s: %v", name, err)
		}
	}
	if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) { return nil, nil })); err != nil {
		t.Fatal(err)
	}
	if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) {
		t.Error("empty existing table read legacy source")
		return nil, failure
	})); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresSharedKeySchemaIsRepeatableAndSkipsImport(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := coredb.CreateSSHUserKeysSchema(ctx, s.db); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) {
		t.Fatal("schema-created table must not import legacy data")
		return nil, nil
	})); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"idx_ssh_user_keys_user_added_at", "idx_ssh_user_keys_added_at"} {
		var exists bool
		if err := s.db.QueryRowContext(ctx, `SELECT to_regclass(?) IS NOT NULL`, name).Scan(&exists); err != nil || !exists {
			t.Fatalf("missing canonical index %s: %v", name, err)
		}
	}
	created, err := s.Create(ctx, "default", CreateKey{LoginName: "alice", PublicKey: testKey(t) + " alice@laptop", ManagerRef: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPublicKey(ctx, "default", created.ID)
	if err != nil || got.ManagerRef != "keep" {
		t.Fatalf("shared model read: %v %v", got, err)
	}
	if err := s.DeletePublicKey(ctx, "default", created.ID, created.Version); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresConcurrentInitializationAndDuplicateCreate(t *testing.T) {
	s := postgresKeys(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var loads atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) { loads.Add(1); return []Key{}, nil })); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if loads.Load() != 1 {
		t.Fatal("migration ran multiple times")
	}
	key := testKey(t)
	var created atomic.Int32
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Create(ctx, "default", CreateKey{LoginName: "alice", PublicKey: key})
			if err == nil {
				created.Add(1)
			} else if !errors.Is(err, ErrConflict) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Fatal("concurrent create duplicated key")
	}
	keys, err := listKeys(s, ctx, "default", "missing")
	if err != nil || keys == nil || len(keys) != 0 {
		t.Fatal("empty list contract lost")
	}
}

func TestPostgresRevocationSubjectMatchingAndRetry(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	if _, err := s.db.NewCreateTable().Model((*coredb.RevokedCertificateModel)(nil)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	store := coredb.NewRevokedCertificateStore(s.db)
	when := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, subject := range []string{"", "specific"} {
		serial := "12"
		if subject != "" {
			serial = "13"
		}
		model := &coredb.RevokedCertificateModel{CertType: "ssh", SerialNumber: serial, SubjectKeyID: subject, RevocationReason: "original", RevokedAt: when}
		if err := store.AddRevokedCertificate(ctx, model); err != nil {
			t.Fatal(err)
		}
		model.RevocationReason = "retry"
		model.RevokedAt = time.Now()
		if err := store.AddRevokedCertificate(ctx, model); err != nil {
			t.Fatal(err)
		}
		for _, candidate := range []string{"specific", "other"} {
			got, err := store.IsCertificateRevoked(ctx, "ssh", serial, candidate)
			if err != nil || got != (subject == "" || subject == candidate) {
				t.Fatalf("subject match: %s %s %v %v", subject, candidate, got, err)
			}
		}
	}
	var rows []coredb.RevokedCertificateModel
	if err := s.db.NewSelect().Model(&rows).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatal("retry duplicated revocation")
	}
	for _, row := range rows {
		if row.RevocationReason != "original" || !row.RevokedAt.Equal(when) {
			t.Fatal("retry overwrote original revocation")
		}
	}
}

func TestPostgresCancelledInitializationCanRetry(t *testing.T) {
	s := postgresKeys(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	load := func(context.Context) ([]Key, error) { return []Key{}, nil }
	if err := s.Initialize(ctx, defaultKeyLoader(load)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel ignored: %v", err)
	}
	if err := s.Initialize(context.Background(), defaultKeyLoader(load)); err != nil {
		t.Fatal(err)
	}
	if _, err := listKeys(s, ctx, "default", "alice"); !errors.Is(err, context.Canceled) {
		t.Fatalf("query cancel ignored: %v", err)
	}
	if keys, err := listKeys(s, context.Background(), "default", "alice"); err != nil || len(keys) != 0 {
		t.Fatalf("query did not recover: %v", err)
	}
}

func TestPostgresTenantRegistrationIsolation(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	if err := s.Initialize(ctx, defaultKeyLoader(func(context.Context) ([]Key, error) { return nil, nil })); err != nil {
		t.Fatal(err)
	}
	const a, b = "te-0000000000000001", "te-0000000000000002"
	raw := testKey(t)
	public, _, _, _, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	one, err := s.Create(ctx, a, CreateKey{LoginName: "robot", PublicKey: raw + " team-a"})
	if err != nil {
		t.Fatal(err)
	}
	if id, err := s.Authenticate(ctx, b, "robot", public); err != nil || id != "" {
		t.Fatalf("unregistered tenant authenticated: %q %v", id, err)
	}
	if id, err := s.Authenticate(ctx, a, "other-user", public); err != nil || id != "" {
		t.Fatalf("wrong registration authenticated: %q %v", id, err)
	}
	two, err := s.Create(ctx, b, CreateKey{LoginName: "robot", PublicKey: raw + " team-b"})
	if err != nil || one.ID == two.ID {
		t.Fatalf("separate registration: %v %v", two, err)
	}
	for id, want := range map[string]string{a: one.ID, b: two.ID} {
		got, err := s.Authenticate(ctx, id, "robot", public)
		if err != nil || got != want {
			t.Fatalf("tenant %s: auth=%s err=%v", id, got, err)
		}
		page, err := s.ListPublicKeys(ctx, id, "robot", 10, 0)
		if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != want {
			t.Fatalf("list=%v err=%v", page, err)
		}
	}
	if _, err := s.GetPublicKey(ctx, a, two.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if err := deleteLoginKey(s, ctx, b, "robot", one.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("legacy delete: %v", err)
	}
	if err := s.DeletePublicKey(ctx, "default", one.ID, one.Version); !errors.Is(err, ErrNotFound) {
		t.Fatalf("default delete: %v", err)
	}
	if err := s.DeletePublicKey(ctx, b, two.ID, two.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPublicKey(ctx, a, one.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "te-INVALID", "*"} {
		if _, err := listKeys(s, ctx, id, ""); !errors.Is(err, ErrInvalid) {
			t.Fatalf("scope %q: %v", id, err)
		}
		if _, err := s.Authenticate(ctx, id, "robot", public); !errors.Is(err, ErrInvalid) {
			t.Fatalf("auth scope %q: %v", id, err)
		}
	}
}

func TestPostgresExistingDefaultAndBusinessSecretImport(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	const a, b = "te-0000000000000001", "te-0000000000000002"
	raw := testKey(t)
	if err := coredb.CreateSSHUserKeysSchema(ctx, s.db); err != nil {
		t.Fatal(err)
	}
	original, err := s.Create(ctx, "default", CreateKey{LoginName: "alice", PublicKey: raw})
	if err != nil {
		t.Fatal(err)
	}
	load := func(ctx context.Context, includeDefault bool) (map[string][]Key, error) {
		if includeDefault {
			t.Fatal("existing default overwritten")
		}
		line := Key{LoginName: "alice", PublicKey: raw, CreatedAt: time.Now().UTC()}
		return map[string][]Key{a: {line}, b: {line, line}}, nil
	}
	if err := s.Initialize(ctx, load); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate import: %v", err)
	}
	if keys, err := listKeys(s, ctx, a, ""); err != nil || len(keys) != 0 {
		t.Fatalf("partial import committed: %v %v", keys, err)
	}
	line := Key{LoginName: "alice", PublicKey: raw, CreatedAt: time.Now().UTC()}
	loaderCalls := 0
	load = func(context.Context, bool) (map[string][]Key, error) {
		loaderCalls++
		return map[string][]Key{a: {line}, b: {line}}, nil
	}
	if err := s.Initialize(ctx, load); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetPublicKey(ctx, "default", original.ID); err != nil || got.ID != original.ID {
		t.Fatalf("default lost: %v %v", got, err)
	}
	keys, err := listKeys(s, ctx, a, "alice")
	if err != nil || len(keys) != 1 {
		t.Fatalf("imported keys: %v %v", keys, err)
	}
	if err := deleteLoginKey(s, ctx, a, "alice", keys[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Initialize(ctx, load); err != nil || loaderCalls != 1 {
		t.Fatalf("restart reloaded source: %d %v", loaderCalls, err)
	}
	if keys, err := listKeys(s, ctx, a, "alice"); err != nil || len(keys) != 0 {
		t.Fatalf("deleted key resurrected: %v %v", keys, err)
	}
	if keys, err := listKeys(s, ctx, b, "alice"); err != nil || len(keys) != 1 {
		t.Fatalf("other tenant lost key: %v %v", keys, err)
	}
}

func TestPostgresScopeMigrationProtectsDowngrade(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	if err := coredb.CreateSSHUserKeysSchema(ctx, s.db); err != nil {
		t.Fatal(err)
	}
	scopeMigration := migrate.NewMigrations()
	for _, m := range coredb.Migrations.Sorted() {
		if m.Name == "00000000000002" {
			scopeMigration.Add(m)
		}
	}
	if len(scopeMigration.Sorted()) != 1 {
		t.Fatal("missing SSH tenant migration")
	}
	migrator := migrate.NewMigrator(s.db, scopeMigration, migrate.WithMarkAppliedOnSuccess(true))
	if err := migrator.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	d, err := s.Create(ctx, "default", CreateKey{LoginName: "admin-ssh", PublicKey: testKey(t)})
	if err != nil {
		t.Fatal(err)
	}
	const id = "te-0000000000000001"
	k, err := s.Create(ctx, id, CreateKey{LoginName: "robot", PublicKey: testKey(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.Rollback(ctx); err == nil {
		t.Fatal("downgrade removed a tenant boundary")
	}
	if _, err := s.GetPublicKey(ctx, id, k.ID); err != nil {
		t.Fatal("rollback damaged registration", err)
	}
	if err := s.DeletePublicKey(ctx, id, k.ID, k.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if key, err := s.GetPublicKey(ctx, "default", d.ID); err != nil || key.ID != d.ID {
		t.Fatalf("default row lost after upgrade: %v %v", key, err)
	}
}

func listKeys(s *PostgresKeys, ctx context.Context, scope, login string) ([]Key, error) {
	page, err := s.ListPublicKeys(ctx, scope, login, 500, 0)
	if err != nil {
		return nil, err
	}
	return page.Items, nil
}
func deleteLoginKey(s *PostgresKeys, ctx context.Context, scope, login, id string) error {
	k, err := s.GetPublicKey(ctx, scope, id)
	if err != nil {
		return err
	}
	if k.LoginName != login {
		return ErrNotFound
	}
	return s.DeletePublicKey(ctx, scope, id, k.Version)
}
