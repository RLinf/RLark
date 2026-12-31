package tenantstore

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// ImportDefaultNodeGrants records allocations for previously visible Nodes
// once per tenancy database. A failed inventory read or write rolls back the
// marker, so the next startup retries with the original tenant seed time.
func (s *TenancyStore) ImportDefaultNodeGrants(ctx context.Context, load func(context.Context, time.Time) ([]string, error)) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		result, err := tx.ExecContext(ctx, `INSERT INTO tenant_data_migrations(name)
			VALUES ('legacy-default-node-grants-v1') ON CONFLICT (name) DO NOTHING`)
		if err != nil {
			return fmt.Errorf("claim node allocation import: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		var cutoff time.Time
		if err := tx.QueryRowContext(ctx, "SELECT created_at FROM tenants WHERE id = ?", tenant.DefaultID).Scan(&cutoff); err != nil {
			return fmt.Errorf("read initial tenancy timestamp: %w", err)
		}
		names, err := load(ctx, cutoff)
		if err != nil || len(names) == 0 {
			return err
		}
		// Order the import with active dispatch. The table lock also covers
		// shared bindings and writes by replicas running an older release.
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('rlark.node-scheduling.v1'))"); err != nil {
			return fmt.Errorf("lock node scheduling: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "LOCK TABLE resource_usage_bindings IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return fmt.Errorf("lock existing node allocations: %w", err)
		}
		ids := make([]string, len(names))
		for i := range ids {
			ids[i] = tenant.NewID(usageBindingIDPrefix)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO resource_usage_bindings
			(id, resource_kind, resource_name, tenant_id, binding_type, allowed_operations, created_at)
			SELECT candidate.id, 'Node', candidate.name, ?, 'exclusive', ARRAY['use','schedule'], now()
			FROM unnest(?::varchar[], ?::varchar[]) AS candidate(id, name)
			WHERE NOT EXISTS (SELECT 1 FROM resource_usage_bindings existing
				WHERE existing.resource_kind = 'Node' AND existing.resource_name = candidate.name)`,
			tenant.DefaultID, pgdialect.Array(ids), pgdialect.Array(names))
		if err != nil {
			return fmt.Errorf("insert historical node allocations: %w", err)
		}
		return nil
	})
}
