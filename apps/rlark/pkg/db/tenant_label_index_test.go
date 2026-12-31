package db

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun/migrate"

	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// startLabelIndexTestDB starts a disposable PostgreSQL container through the
// docker CLI and returns an open, unmigrated DB handle. The container and the
// connection are torn down with the test. The CLI is driven directly so that no
// container framework enters the module dependency graph.
func startLabelIndexTestDB(t *testing.T) *DB {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping tenant label index tests: they need Docker to run a real PostgreSQL container; rerun without -short")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatalf("the docker CLI is required to run the tenant label index tests: %v", err)
	}

	image := os.Getenv("RLARK_TEST_POSTGRES_IMAGE")
	if image == "" {
		image = "postgres:16-alpine"
	}
	cfg := DefaultConfig()
	out, err := exec.Command(docker, "run", "--detach", "--rm",
		"--publish", "127.0.0.1::5432",
		"--env", "POSTGRES_DB="+cfg.Database,
		"--env", "POSTGRES_USER="+cfg.User,
		"--env", "POSTGRES_PASSWORD="+cfg.Password,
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

	cfg.Host = "127.0.0.1"
	cfg.Port = labelIndexPublishedPort(t, docker, container)
	return openLabelIndexDBWhenReady(t, cfg)
}

// labelIndexPublishedPort reports the host port docker published for PostgreSQL.
// The mapping can be momentarily absent right after the container starts, so it
// is polled rather than read once.
func labelIndexPublishedPort(t *testing.T, docker, container string) int {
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

// openLabelIndexDBWhenReady opens the database once PostgreSQL accepts
// connections. The container reports its port before the server finishes
// initializing, so the readiness check belongs to the caller rather than docker.
func openLabelIndexDBWhenReady(t *testing.T, cfg Config) *DB {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		d, err := Open(cfg)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err = d.PingContext(ctx)
			cancel()
			if err == nil {
				t.Cleanup(func() { _ = d.Close() })
				return d
			}
			_ = d.Close()
		}
		if time.Now().After(deadline) {
			t.Fatalf("postgres did not accept connections: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestTenantLabelIndexRepair verifies the repair migration against a real
// PostgreSQL. It covers only the core resource-table indexes: the tenancy tables
// belong to the Gateway extension database and are tested in that module.
func TestTenantLabelIndexRepair(t *testing.T) {
	d := startLabelIndexTestDB(t)
	ctx := context.Background()

	// An existing deployment applied the baseline migration long before the
	// repair existed, so baseline and repair sit in separate migration groups and
	// Rollback can only reach the repair. On a fresh database a single Migrate
	// would place both in one group, and rolling that group back runs the
	// baseline Down after the repair Down, dropping the tables whose legacy
	// indexes the rollback just restored. Apply the baseline alone first so the
	// test reproduces the deployed grouping instead of a state that cannot occur.
	baseline := migrate.NewMigrations()
	sorted := Migrations.Sorted()
	if len(sorted) == 0 {
		t.Fatal("no migrations are registered")
	}
	baseline.Add(sorted[0])
	baselineMigrator := migrate.NewMigrator(d.DB, baseline, migrate.WithMarkAppliedOnSuccess(true))
	if err := baselineMigrator.Init(ctx); err != nil {
		t.Fatalf("init baseline migrator: %v", err)
	}
	if _, err := baselineMigrator.Migrate(ctx); err != nil {
		t.Fatalf("migrate baseline: %v", err)
	}

	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	t.Run("Indexes", func(t *testing.T) {
		for _, table := range tenantLabelIndexTables {
			var indexdef string
			if err := d.NewSelect().Table("pg_indexes").Column("indexdef").
				Where("indexname = ?", "idx_"+table+"_tenant_label").Scan(ctx, &indexdef); err != nil {
				t.Fatalf("tenant label index on %s missing: %v", table, err)
			}
			if !strings.Contains(indexdef, tenant.IDLabel) || !strings.Contains(indexdef, "COALESCE") {
				t.Errorf("index on %s does not normalize the tenant label: %s", table, indexdef)
			}
		}
		for name := range legacyTenantIndexes {
			exists, err := d.NewSelect().Table("pg_indexes").Where("indexname = ?", name).Exists(ctx)
			if err != nil {
				t.Fatalf("check legacy index %s: %v", name, err)
			}
			if exists {
				t.Errorf("legacy broken index %s still exists", name)
			}
		}
	})

	t.Run("MatchesQueryExpression", func(t *testing.T) {
		// Postgres only uses an expression index when the parsed predicate
		// matches the index definition. Proving the planner picks the index for
		// exactly the expression labelColumnExpr emits is the contract the
		// repair exists for.
		conn, err := d.Conn(ctx)
		if err != nil {
			t.Fatalf("acquire connection: %v", err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, "SET enable_seqscan = off"); err != nil {
			t.Fatalf("disable seqscan: %v", err)
		}
		expr, args := labelColumnExpr("jobs", tenant.IDLabel)
		args = append(args, "some-tenant")
		rows, err := conn.QueryContext(ctx, "EXPLAIN SELECT count(*) FROM jobs WHERE "+expr+" = ?", args...)
		if err != nil {
			t.Fatalf("explain: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var plan strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan plan: %v", err)
			}
			plan.WriteString(line)
			plan.WriteString("\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("read plan: %v", err)
		}
		if !strings.Contains(plan.String(), "idx_jobs_tenant_label") {
			t.Errorf("planner does not use idx_jobs_tenant_label for the labelColumnExpr predicate; the expressions diverge:\n%s", plan.String())
		}
	})

	t.Run("RollbackRestoresLegacyIndexes", func(t *testing.T) {
		if err := d.Rollback(ctx); err != nil {
			t.Fatalf("rollback: %v", err)
		}
		for name := range legacyTenantIndexes {
			exists, err := d.NewSelect().Table("pg_indexes").Where("indexname = ?", name).Exists(ctx)
			if err != nil {
				t.Fatalf("check legacy index %s after rollback: %v", name, err)
			}
			if !exists {
				t.Errorf("rollback did not restore legacy index %s", name)
			}
		}
		for _, table := range tenantLabelIndexTables {
			exists, err := d.NewSelect().Table("pg_indexes").Where("indexname = ?", "idx_"+table+"_tenant_label").Exists(ctx)
			if err != nil {
				t.Fatalf("check tenant label index on %s after rollback: %v", table, err)
			}
			if exists {
				t.Errorf("rollback left idx_%s_tenant_label in place", table)
			}
		}
		if err := d.Migrate(ctx); err != nil {
			t.Fatalf("re-migrate after rollback: %v", err)
		}
	})
}
