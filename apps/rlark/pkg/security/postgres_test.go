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

func TestPostgresLegacyImportRestartAndStableDeletion(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	when := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.db.NewCreateTable().Model((*coredb.SSHUserKeyModel)(nil)).Exec(ctx); err != nil {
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
	if err := s.Initialize(ctx, load); err != nil {
		t.Fatal(err)
	}
	keys, err := s.List(ctx, "alice")
	if err != nil || len(keys) != 1 || keys[0].ID != "sk-1" || keys[0].PublicKey != key || keys[0].Notes != "keep notes" || !keys[0].AddedAt.Equal(when) {
		t.Fatalf("existing row overwritten: %v %v", keys, err)
	}
	parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	if id, err := s.Authenticate(ctx, "alice", parsed); err != nil || id != "sk-1" {
		t.Fatalf("old comment broke authentication: %s %v", id, err)
	}
	if _, err := s.Create(ctx, CreateKey{User: "bob", PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(parsed))) + " other-comment"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("equivalent key accepted: %v", err)
	}
	if err := s.Delete(ctx, "alice", keys[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Initialize(ctx, load); err != nil {
		t.Fatal(err)
	}
	newKey, err := s.Create(ctx, CreateKey{User: "alice", PublicKey: testKey(t)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "alice", "sk-1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("old ID deleted replacement")
	}
	if err := s.Delete(ctx, "bob", newKey.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign owner deleted key")
	}
	if err := s.Delete(ctx, "alice", newKey.ID); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresCommentsSurviveImportAndCreate(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	imported := testKey(t) + " alice@laptop"
	if err := s.Initialize(ctx, func(context.Context) ([]Key, error) {
		return []Key{{User: "alice", PublicKey: imported, AddedAt: time.Now()}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	created := testKey(t) + " bob@desktop"
	if _, err := s.Create(ctx, CreateKey{User: "bob", PublicKey: created}); err != nil {
		t.Fatal(err)
	}
	for user, raw := range map[string]string{"alice": imported, "bob": created} {
		keys, err := s.List(ctx, user)
		if err != nil || len(keys) != 1 || keys[0].PublicKey != raw {
			t.Fatalf("comment lost: %v %v", keys, err)
		}
		parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if id, err := s.Authenticate(ctx, user, parsed); err != nil || id == "" {
			t.Fatalf("authentication failed: %s %v", id, err)
		}
	}
}

func TestPublicKeyResourcePaginationAndIdentity(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	if err := s.Initialize(ctx, func(context.Context) ([]Key, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	first, err := s.Create(ctx, CreateKey{User: "alice", PublicKey: testKey(t), Notes: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, CreateKey{User: "bob", PublicKey: testKey(t)}); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListPublicKeys(ctx, "", 1, 0)
	if err != nil || page.Total != 2 || len(page.Items) != 1 || !page.HasMore || page.Items[0].ID != first.ID || page.Items[0].Fingerprint == "" || page.Items[0].Algorithm == "" {
		t.Fatalf("page: %#v %v", page, err)
	}
	filtered, err := s.ListPublicKeys(ctx, "bob", 10, 0)
	if err != nil || filtered.Total != 1 || filtered.Items[0].Subject.Name != "bob" {
		t.Fatalf("subject filter: %#v %v", filtered, err)
	}
	key, err := s.GetPublicKey(ctx, first.ID)
	if err != nil || key.Notes != "keep" {
		t.Fatalf("get: %#v %v", key, err)
	}
	if _, err := s.GetPublicKey(ctx, "0"); !errors.Is(err, ErrInvalid) {
		t.Fatal("legacy index accepted by resource API")
	}
	if err := s.DeletePublicKey(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPublicKey(ctx, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted key remains")
	}
}

func TestPostgresMigrationConflictRollsBackAndRecovers(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	key := testKey(t)
	if err := s.Initialize(ctx, func(context.Context) ([]Key, error) {
		return []Key{{User: "alice", PublicKey: key}, {User: "bob", PublicKey: key}}, nil
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate import accepted: %v", err)
	}
	var marker sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT to_regclass('ssh_user_keys')::text`).Scan(&marker); err != nil || marker.Valid {
		t.Fatal("failed import left table")
	}
	if err := s.Initialize(ctx, func(context.Context) ([]Key, error) {
		return []Key{{User: "alice", PublicKey: key, AddedAt: time.Now()}}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresLegacyReadFailureRollsBackTableCreation(t *testing.T) {
	s := postgresKeys(t)
	ctx := context.Background()
	failure := errors.New("legacy source unavailable")
	if err := s.Initialize(ctx, func(context.Context) ([]Key, error) { return nil, failure }); !errors.Is(err, failure) {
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
	if err := s.Initialize(ctx, func(context.Context) ([]Key, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.Initialize(ctx, func(context.Context) ([]Key, error) {
		t.Error("empty existing table read legacy source")
		return nil, failure
	}); err != nil {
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
	if err := s.Initialize(ctx, func(context.Context) ([]Key, error) {
		t.Fatal("schema-created table must not import legacy data")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"idx_ssh_user_keys_user_added_at", "idx_ssh_user_keys_added_at"} {
		var exists bool
		if err := s.db.QueryRowContext(ctx, `SELECT to_regclass(?) IS NOT NULL`, name).Scan(&exists); err != nil || !exists {
			t.Fatalf("missing canonical index %s: %v", name, err)
		}
	}
	created, err := s.Create(ctx, CreateKey{User: "alice", PublicKey: testKey(t) + " alice@laptop", Notes: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPublicKey(ctx, created.ID)
	if err != nil || got.Notes != "keep" {
		t.Fatalf("shared model read: %v %v", got, err)
	}
	if err := s.DeletePublicKey(ctx, created.ID); err != nil {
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
			if err := s.Initialize(ctx, func(context.Context) ([]Key, error) { loads.Add(1); return []Key{}, nil }); err != nil {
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
			_, err := s.Create(ctx, CreateKey{User: "alice", PublicKey: key})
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
	keys, err := s.List(ctx, "missing")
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
	if err := s.Initialize(ctx, load); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel ignored: %v", err)
	}
	if err := s.Initialize(context.Background(), load); err != nil {
		t.Fatal(err)
	}
	if _, err := s.List(ctx, "alice"); !errors.Is(err, context.Canceled) {
		t.Fatalf("query cancel ignored: %v", err)
	}
	if keys, err := s.List(context.Background(), "alice"); err != nil || len(keys) != 0 {
		t.Fatalf("query did not recover: %v", err)
	}
}
