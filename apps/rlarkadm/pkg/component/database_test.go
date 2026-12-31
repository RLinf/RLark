package component

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	coredb "github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/constants"
	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/types"
	"github.com/uptrace/bun/driver/pgdriver"
)

func databaseTestConfig() *types.DeployConfig {
	c := &types.DeployConfig{Plane: types.PlaneControl, Kubernetes: &types.KubernetesEnv{ManagementAPI: "kubernetes", ServerImage: "core:test", GatewayImage: "gateway:test"}}
	c.DB = &types.DBConfig{Host: "postgresql", Port: 5432, Database: "rlark_core", User: "rlark_core", Password: "core-runtime-test-only"}
	c.GatewayDB = &types.DBConfig{Host: "postgresql", Port: 5432, Database: "rlark_gateway", User: "rlark_gateway", Password: "gateway-runtime-test-only"}
	core, gateway := *c.DB, *c.GatewayDB
	core.User, core.Password = "core_migration", "core-migration-test-only"
	gateway.User, gateway.Password = "gateway_migration", "gateway-migration-test-only"
	c.DBMigration, c.GatewayDBMigration = &core, &gateway
	return c
}

func TestDatabaseRuntimeIsolationAndOrdering(t *testing.T) {
	cfg := databaseTestConfig()
	positions := map[string]int{}
	for i, c := range ComponentsForPlane(cfg) {
		positions[c.Name] = i
		if c.Name == constants.ComponentPostgresql {
			t.Fatal("external database must not deploy PostgreSQL")
		}
		if c.Name != constants.ComponentGateway && c.Name != constants.ComponentServer && c.Name != constants.ComponentControllerManager {
			continue
		}
		dep := Deployment(cfg, &c)
		want := "rlark-core-db"
		if c.Name == constants.ComponentGateway {
			want = "rlark-gateway-db"
		}
		for _, v := range dep.Spec.Template.Spec.Volumes {
			if v.Name == "db-config" && (v.Secret == nil || v.Secret.SecretName != want) {
				t.Fatal("wrong runtime database Secret")
			}
		}
		if dep.Spec.Template.Spec.Containers[0].ReadinessProbe == nil {
			t.Fatal("missing database-aware readiness probe")
		}
	}
	if positions[constants.ComponentServer] >= positions[constants.ComponentGateway] {
		t.Fatal("Gateway must follow Server")
	}
	cfg.Postgresql = &types.PostgresqlConfig{Enabled: true, User: "bootstrap", Password: "bootstrap-secret"}
	for i, c := range ComponentsForPlane(cfg) {
		positions[c.Name] = i
		if c.Name == constants.ComponentPostgresql {
			dep := Deployment(cfg, &c)
			if *dep.Spec.Replicas != 1 {
				t.Fatal("PostgreSQL must not inherit application replicas")
			}
			for _, env := range dep.Spec.Template.Spec.Containers[0].Env {
				if env.Name == "POSTGRES_PASSWORD" && (env.Value != "" || env.ValueFrom == nil) {
					t.Fatal("bootstrap credential embedded in Pod env")
				}
			}
		}
	}
	if positions[constants.ComponentPostgresql] >= positions[constants.ComponentServer] {
		t.Fatal("Server initialization must follow PostgreSQL")
	}
}

func TestBootstrapSQLAndChartDatabaseContracts(t *testing.T) {
	cfg := databaseTestConfig()
	script, err := PostgreSQLBootstrapSQL(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"REVOKE ALL ON DATABASE", "REVOKE ALL ON SCHEMA public", "ALTER DEFAULT PRIVILEGES", "NOSUPERUSER NOCREATEDB NOCREATEROLE"} {
		if !strings.Contains(script, want) {
			t.Fatal("missing bootstrap privilege boundary", want)
		}
	}
	rendered := renderChart(t, "--set", "postgresql.enabled=true", "--set", "postgresql.user=bootstrap", "--set", "postgresql.password=bootstrap-test-only")
	for _, line := range strings.Split(strings.TrimSpace(script), "\n") {
		if !strings.Contains(rendered, line) {
			t.Fatalf("chart is missing bootstrap SQL statement: %s", strings.Split(line, " PASSWORD ")[0])
		}
	}
	if strings.Contains(rendered, "kind: ConfigMap\nmetadata:\n  name: rlark-db-config") {
		t.Fatal("database credentials must not use ConfigMaps")
	}
	if strings.Contains(rendered, "initialize-storage") {
		t.Fatal("deployment must not require separate initialization commands")
	}
	for _, flag := range []string{"--db-migration-config=", "--application-db-migration-config="} {
		if !strings.Contains(rendered, flag) {
			t.Fatal("missing startup initialization connection", flag)
		}
	}
}

func TestPostgreSQLBootstrapAccountIsolation(t *testing.T) {
	dsn := os.Getenv("RLARK_DEPLOYMENT_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RLARK_DEPLOYMENT_TEST_DB_DSN for PostgreSQL account isolation tests")
	}
	adminURL, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	open := func(u *url.URL) *sql.DB { return sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(u.String()))) }
	admin := open(adminURL)
	t.Cleanup(func() { _ = admin.Close() })
	cfg := databaseTestConfig()
	reader := *cfg.GatewayDB
	reader.User = "reader"
	cfg.NodeAllocationDB = &reader
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	for _, c := range []*types.DBConfig{cfg.DB, cfg.DBMigration, cfg.GatewayDB, cfg.GatewayDBMigration, cfg.NodeAllocationDB} {
		c.Database += "_" + suffix
		c.User += "_" + suffix
		c.Password = "test:p@ss'word\\" + suffix
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, c := range []*types.DBConfig{cfg.DB, cfg.GatewayDB} {
			if _, err := admin.ExecContext(cleanupCtx, `DROP DATABASE IF EXISTS "`+c.Database+`" WITH (FORCE)`); err != nil {
				t.Error(err)
			}
		}
		for _, c := range []*types.DBConfig{cfg.DB, cfg.DBMigration, cfg.GatewayDB, cfg.GatewayDBMigration, cfg.NodeAllocationDB} {
			if _, err := admin.ExecContext(cleanupCtx, `DROP ROLE IF EXISTS "`+c.User+`"`); err != nil {
				t.Error(err)
			}
		}
	})
	script, err := PostgreSQLBootstrapSQL(cfg)
	if err != nil {
		t.Fatal(err)
	}
	currentURL := *adminURL
	current := open(&currentURL)
	defer func() { _ = current.Close() }()
	for _, line := range strings.Split(script, "\n") {
		if line == "" || strings.HasPrefix(line, "\\set") {
			continue
		}
		if strings.HasPrefix(line, "\\connect ") {
			_ = current.Close()
			currentURL.Path = "/" + strings.Trim(strings.TrimPrefix(line, "\\connect "), `"`)
			current = open(&currentURL)
			continue
		}
		if _, err := current.ExecContext(ctx, line); err != nil {
			t.Fatal("bootstrap failed:", err)
		}
	}
	connectionConfig := func(c *types.DBConfig) coredb.Config {
		u := *adminURL
		u.User = url.UserPassword(c.User, c.Password)
		u.Path = "/" + c.Database
		return coredb.Config{Host: u.Hostname(), Port: cfg.DB.Port, Database: c.Database, User: c.User, Password: c.Password, MaxOpenConns: 1}
	}
	// Parse the actual test listener port, not the deploy-time service port.
	if adminURL.Port() != "" {
		port, err := strconv.Atoi(adminURL.Port())
		if err != nil {
			t.Fatal(err)
		}
		cfg.DB.Port = port
	}
	projection, err := coredb.Open(connectionConfig(cfg.NodeAllocationDB))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = projection.Close() }()
	var readOnly string
	if err := projection.QueryRowContext(ctx, "SHOW transaction_read_only").Scan(&readOnly); err != nil || readOnly != "on" {
		t.Fatalf("reader mode=%q: %v", readOnly, err)
	}
	gatewayOwner, err := coredb.Open(connectionConfig(cfg.GatewayDBMigration))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gatewayOwner.Close() }()
	if _, err := gatewayOwner.ExecContext(ctx, "CREATE TABLE private_data(id int)"); err != nil {
		t.Fatal(err)
	}
	if _, err := projection.ExecContext(ctx, "SELECT * FROM private_data"); err == nil {
		t.Fatal("reader inherited default table grants")
	}
	owner, err := coredb.Open(connectionConfig(cfg.DBMigration))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = owner.Close() }()
	// Concurrent initializers must also progress with a one-connection pool.
	errors := make(chan error, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Add(1)
		go func() { defer workers.Done(); errors <- owner.Migrate(ctx) }()
	}
	workers.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := security.NewPostgresKeys(owner.DB).Initialize(ctx, func(context.Context, bool) (map[string][]security.Key, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	runtime, err := coredb.Open(connectionConfig(cfg.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runtime.Close() }()
	if err := runtime.VerifyMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := security.NewPostgresKeys(runtime.DB).ListPublicKeys(ctx, "default", "", 10, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.ExecContext(ctx, "CREATE TABLE forbidden_runtime_ddl(id integer)"); err == nil {
		t.Fatal("runtime can create schema objects")
	}
	if _, err := runtime.ExecContext(ctx, "ALTER TABLE ssh_user_keys ADD COLUMN forbidden integer"); err == nil {
		t.Fatal("runtime owns core tables")
	}
	if err := coredb.NewRevokedCertificateStore(runtime.DB).AddRevokedCertificate(ctx, &coredb.RevokedCertificateModel{CertType: "x509", SerialNumber: "isolation-test", RevokedAt: time.Now()}); err != nil {
		t.Fatal("runtime cannot write core security:", err)
	}
	wrong := connectionConfig(cfg.DB)
	wrong.Database = cfg.GatewayDB.Database
	if other, err := coredb.Open(wrong); err == nil {
		_ = other.Close()
		t.Fatal("core runtime can connect to Gateway database")
	}
	if _, err := admin.ExecContext(ctx, `ALTER ROLE "`+cfg.DB.User+`" NOLOGIN`); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1`, cfg.DB.User); err != nil {
		t.Fatal(err)
	}
	if err := runtime.HealthCheck(ctx); err == nil {
		t.Fatal("database authentication outage did not fail health check")
	}
	if _, err := admin.ExecContext(ctx, `ALTER ROLE "`+cfg.DB.User+`" LOGIN`); err != nil {
		t.Fatal(err)
	}
	if err := runtime.HealthCheck(ctx); err != nil {
		t.Fatal("database health did not recover:", err)
	}
	if err := runtime.VerifyMigrations(ctx); err != nil {
		t.Fatal("recovery requires no runtime DDL:", err)
	}
}

func TestAllocationReaderDeployment(t *testing.T) {
	for _, mode := range []string{"legacy", "external", "managed"} {
		t.Run(mode, func(t *testing.T) {
			cfg := databaseTestConfig()
			reader := *cfg.GatewayDB
			reader.User, reader.Password = "allocation_reader", "test-reader-only"
			if mode != "legacy" {
				cfg.NodeAllocationDB = &reader
			}
			if mode == "managed" {
				cfg.Postgresql = &types.PostgresqlConfig{Enabled: true, User: "bootstrap", Password: "bootstrap-test-only"}
			}
			positions := map[string]int{}
			for i, c := range ComponentsForPlane(cfg) {
				positions[c.Name] = i
				if c.Name != constants.ComponentControllerManager && c.Name != constants.ComponentServer && c.Name != constants.ComponentGateway {
					continue
				}
				pod := Deployment(cfg, &c).Spec.Template.Spec
				ctr := pod.Containers[0]
				want := c.Name == constants.ComponentControllerManager && mode != "legacy"
				args := strings.Join(ctr.Args, " ")
				if strings.Contains(args, "--node-allocation-db-config="+constants.NodeAllocationDBConfigPath) != want || strings.Contains(args, reader.Password) {
					t.Fatalf("wrong allocation arguments on %s", c.Name)
				}
				if strings.Contains(args, "--node-allocation-reader="+reader.User) != (mode == "managed" && c.Name == constants.ComponentGateway) {
					t.Errorf("incorrect grant configuration on %s", c.Name)
				}
				var mounted, secret bool
				for _, v := range pod.Volumes {
					if v.Secret != nil && v.Secret.SecretName == constants.NodeAllocationDBSecret {
						secret = v.Name == "node-allocation-db" && *v.Secret.DefaultMode == 0400
					}
				}
				for _, v := range ctr.VolumeMounts {
					if v.Name == "node-allocation-db" {
						mounted = v.ReadOnly && v.SubPath == "db.yaml" && v.MountPath == constants.NodeAllocationDBConfigPath
					}
				}
				if mounted != want || secret != want {
					t.Errorf("reader mount mismatch on %s", c.Name)
				}
			}
			if mode != "legacy" && positions[constants.ComponentControllerManager] <= positions[constants.ComponentGateway] {
				t.Fatal("controller scheduled before Gateway")
			}
		})
	}
}

func TestAllocationReaderChart(t *testing.T) {
	if strings.Contains(renderChart(t), "node-allocation") {
		t.Fatal("legacy values enabled allocation scheduling")
	}
	reader := "--set=nodeAllocationDB.host=postgresql,nodeAllocationDB.port=5432,nodeAllocationDB.database=rlark_gateway,nodeAllocationDB.user=reader,nodeAllocationDB.password=reader-test-only"
	external := renderChart(t, reader)
	for _, want := range []string{"--node-allocation-db-config=" + constants.NodeAllocationDBConfigPath, "secretName: " + constants.NodeAllocationDBSecret, "mountPath: " + constants.NodeAllocationDBConfigPath} {
		if strings.Count(external, want) != 1 {
			t.Fatalf("expected one occurrence of %q", want)
		}
	}
	if strings.Contains(external, "--node-allocation-reader=") {
		t.Fatal("external database grants belong to its administrator")
	}
	managed := renderChart(t, reader, "--set", "postgresql.enabled=true,postgresql.user=bootstrap,postgresql.password=bootstrap-test-only")
	cfg := databaseTestConfig()
	r := *cfg.GatewayDB
	r.User, r.Password = "reader", "reader-test-only"
	cfg.NodeAllocationDB = &r
	sql, err := PostgreSQLBootstrapSQL(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range append(strings.Split(strings.TrimSpace(sql), "\n"), "--node-allocation-reader=reader") {
		if !strings.Contains(managed, line) {
			t.Fatalf("chart missing %s", strings.Split(line, " PASSWORD ")[0])
		}
	}
}
