package db

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// tenantLabelIndexTables lists the resource tables that get a tenant-label
// expression index matching the SQL predicate labelColumnExpr produces, so
// tenant-filtered list queries can use the index.
var tenantLabelIndexTables = []string{
	"jobs", "latest_jobs",
	"tasks", "latest_tasks",
	"workflows", "latest_workflows",
}

// legacyTenantIndexes are the broken expression indexes created by the initial
// migration: 'metadata.labels' is not a JSONB path, so the expression always
// evaluates to NULL and the indexes never match any query.
var legacyTenantIndexes = map[string]string{
	"idx_jobs_raw_labels_tenant":             "jobs",
	"idx_latest_jobs_raw_labels_tenant":      "latest_jobs",
	"idx_workflows_raw_labels_tenant":        "workflows",
	"idx_latest_workflows_raw_labels_tenant": "latest_workflows",
}

// tenantLabelIndexSQL renders the CREATE INDEX statement for one resource
// table. It reuses labelColumnExpr so the index expression is, by
// construction, identical to the predicate resource_store.go emits; Postgres
// only uses an expression index when the parsed expressions match. The bind
// arguments are formatted into the DDL client-side by bun's ExecContext.
func tenantLabelIndexSQL(table string) (string, []any) {
	expr, args := labelColumnExpr(table, tenant.IDLabel)
	return fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_%s_tenant_label ON %s ((%s))", table, table, expr), args
}

// The tenant tables themselves are owned by the Gateway extension database and
// are not created by core migrations. This migration only repairs the
// resource-table tenant indexes in the core resource database.
func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		// Drop the broken 'metadata.labels' expressions and recreate them with
		// the exact expression the list queries use, including tasks/latest_tasks
		// which previously had none.
		for name := range legacyTenantIndexes {
			if _, err := db.ExecContext(ctx, "DROP INDEX IF EXISTS "+name); err != nil {
				return fmt.Errorf("drop legacy tenant index %s: %w", name, err)
			}
		}
		for _, table := range tenantLabelIndexTables {
			stmt, args := tenantLabelIndexSQL(table)
			if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
				return fmt.Errorf("create tenant label index on %s: %w", table, err)
			}
		}
		return nil
	}, func(ctx context.Context, db *bun.DB) error {
		for _, table := range tenantLabelIndexTables {
			if _, err := db.ExecContext(ctx, fmt.Sprintf("DROP INDEX IF EXISTS idx_%s_tenant_label", table)); err != nil {
				return fmt.Errorf("drop tenant label index on %s: %w", table, err)
			}
		}
		for name, table := range legacyTenantIndexes {
			stmt := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s ((raw->'metadata.labels'->>'tenant'))", name, table)
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("restore legacy tenant index %s: %w", name, err)
			}
		}
		return nil
	})
}
