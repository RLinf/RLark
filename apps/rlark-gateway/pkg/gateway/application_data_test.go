package gateway

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/appdata"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/uptrace/bun/driver/pgdriver"
	"go.yaml.in/yaml/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	metafake "k8s.io/client-go/metadata/fake"
)

func applicationTestConfig(t *testing.T) Config {
	t.Helper()
	dsn := os.Getenv("RLARK_GATEWAY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RLARK_GATEWAY_TEST_DB_DSN for startup initialization test")
	}
	ctx := context.Background()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	name := "gateway_startup_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		t.Fatal(errors.Join(err, admin.Close()))
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(ctx, `DROP DATABASE "`+name+`" WITH (FORCE)`); err != nil {
			t.Error(err)
		}
		if err := admin.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg := appdata.DefaultConfig()
	cfg.Host = u.Hostname()
	cfg.Port, err = strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = name
	cfg.User = u.User.Username()
	cfg.Password, _ = u.User.Password()
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "db.yaml")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	config := DefaultConfig()
	config.ApplicationDBConfigPath = file
	config.ApplicationDBMigrationConfigPath = file
	config.StorageManaged = true
	return config
}

func TestApplicationStartupInitializesAndRestartsWithoutLegacyReads(t *testing.T) {
	config := applicationTestConfig(t)
	ctx := context.Background()
	resources := metafake.NewSimpleMetadataClient(runtime.NewScheme())
	client := fake.NewSimpleClientset()
	if err := access.EnsureAuthSecret(ctx, client, "test"); err != nil {
		t.Fatal(err)
	}
	first := NewGateway(config)
	if _, err := first.initializeApplicationData(ctx, client, resources, "test"); err != nil {
		t.Fatal(err)
	}
	var indexes int
	if err := first.applicationDB.DB().QueryRowContext(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname=current_schema()
	    AND tablename='users' AND indexdef LIKE 'CREATE UNIQUE INDEX % (username)'`).Scan(&indexes); err != nil || indexes != 1 {
		t.Fatalf("directory username indexes %d: %v", indexes, err)
	}
	// Model an upgrade from application settings: the database password
	// changed after import, the Secret still has the original password, and
	// the target store has a partially seeded admin credential.
	secret, err := client.CoreV1().Secrets("test").Get(ctx, common.UIAuthSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	oldPassword := string(secret.Data[common.UIAuthUserPasswordKey])
	dbPassword := strings.Repeat("long-password", 10)
	hash, err := access.HashPassword(dbPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.applicationDB.DB().ExecContext(ctx, `UPDATE rlark_gateway_settings SET value=to_jsonb($1::text) WHERE key='auth.user.passwordHash'`, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := first.applicationDB.DB().ExecContext(ctx, `DELETE FROM user_credentials WHERE subject_id=$1`, "u-user"); err != nil {
		t.Fatal(err)
	}
	if _, err := first.applicationDB.DB().ExecContext(ctx, `UPDATE user_credentials SET must_change_password=true WHERE subject_id=$1`, "u-admin"); err != nil {
		t.Fatal(err)
	}
	checkHistoricalNodeImport(t, first)
	if err := first.applicationDB.Close(); err != nil {
		t.Fatal(err)
	}
	// Only the database is authoritative when a settings table already exists.
	second := NewGateway(config)
	users, err := second.initializeApplicationData(ctx, client, resources, "test")
	if err != nil {
		t.Fatal(err)
	}
	user, err := users.Authenticate(ctx, "user", dbPassword)
	if err != nil || user.ID != "u-user" {
		t.Fatalf("migrated login failed: %v", err)
	}
	if _, err := users.Authenticate(ctx, "user", oldPassword); !errors.Is(err, access.ErrInvalidCredentials) {
		t.Fatalf("stale Secret credential was not rejected: %v", err)
	}
	var copied string
	if err := second.applicationDB.DB().QueryRowContext(ctx, `SELECT password_hash FROM user_credentials WHERE subject_id=$1`, "u-user").Scan(&copied); err != nil || copied != hash {
		t.Fatalf("stored application hash was not copied intact: %v", err)
	}
	adminUser, err := users.Authenticate(ctx, "admin", string(secret.Data[common.UIAuthAdminPasswordKey]))
	if err != nil || !adminUser.MustChangePassword {
		t.Fatalf("existing credential changed: %v", err)
	}
	if err := second.applicationDB.Close(); err != nil {
		t.Fatal(err)
	}
	// The existing settings table skips import even with a changed namespace.
	config.UseDatabaseUserSystem = true
	third := NewGateway(config)
	plugin, err := third.initializeApplicationData(ctx, fake.NewSimpleClientset(), resources, "other")
	if err != nil {
		t.Fatal(err)
	}
	dbProvider, ok := plugin.(*access.DatabaseUserSystemProvider)
	if !ok {
		t.Fatal("database provider was not selected")
	}
	restored, err := dbProvider.Authenticate(ctx, user.Username, dbPassword)
	if err != nil || restored.ID != user.ID {
		t.Fatalf("database provider did not preserve the account: %v", err)
	}
	rotated, err := access.GenerateTemporaryPassword()
	if err != nil {
		t.Fatal(err)
	}
	if err := dbProvider.ChangeLocalPassword(ctx, user.ID, dbPassword, rotated); err != nil {
		t.Fatal(err)
	}
	if err := third.importLegacyNodeGrants(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := third.applicationDB.Close(); err != nil {
		t.Fatal(err)
	}

	config.UseDatabaseUserSystem = false
	fourth := NewGateway(config)
	defaultProvider, err := fourth.initializeApplicationData(ctx, fake.NewSimpleClientset(), resources, "test")
	if err != nil {
		t.Fatal(err)
	}
	restored, err = defaultProvider.Authenticate(ctx, user.Username, rotated)
	if err != nil || restored.ID != user.ID {
		t.Fatalf("default provider lost rotated credentials: %v", err)
	}
	if err := fourth.applicationDB.Close(); err != nil {
		t.Fatal(err)
	}
}
