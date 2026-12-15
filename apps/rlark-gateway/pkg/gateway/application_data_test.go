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
	"github.com/uptrace/bun/driver/pgdriver"
	"go.yaml.in/yaml/v2"
	"k8s.io/client-go/kubernetes/fake"
)

func TestApplicationStartupInitializesAndRestartsWithoutLegacyReads(t *testing.T) {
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
	client := fake.NewSimpleClientset()
	if err := access.EnsureAuthSecret(ctx, client, "test"); err != nil {
		t.Fatal(err)
	}
	first := NewGateway(config)
	if _, err := first.initializeApplicationData(ctx, client, "test"); err != nil {
		t.Fatal(err)
	}
	if err := first.applicationDB.Close(); err != nil {
		t.Fatal(err)
	}
	// The persisted import is sufficient on restart even when the legacy auth source is gone.
	second := NewGateway(config)
	if _, err := second.initializeApplicationData(ctx, fake.NewSimpleClientset(), "test"); err != nil {
		t.Fatal(err)
	}
	if err := second.applicationDB.Close(); err != nil {
		t.Fatal(err)
	}
	// The existing settings table skips import even with a changed namespace.
	third := NewGateway(config)
	if _, err := third.initializeApplicationData(ctx, fake.NewSimpleClientset(), "other"); err != nil {
		t.Fatal(err)
	}
	if err := third.applicationDB.Close(); err != nil {
		t.Fatal(err)
	}
}
