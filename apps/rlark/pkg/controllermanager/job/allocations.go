package job

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// NodeGrants contains the subject tenant's schedule grants and all exclusive
// reservations. A configured reader must provide a non-nil snapshot, even
// when empty. Only dispatch without a reader uses legacy Node ownership.
type NodeGrants map[string]bool

func (g NodeGrants) allows(tenantID string, node *api.Node, nameCount int) bool {
	if g != nil {
		return g[node.Name] && nameCount == 1
	}
	return tenant.IDOf(node) == tenantID
}

// NodeAllocationReader keeps allocation changes serialized with dispatch until
// the resulting Task writes are visible to the management API.
type NodeAllocationReader interface {
	WithNodeAllocations(context.Context, string, func(NodeGrants) error) error
}

// PostgresNodeAllocations reads only the versioned view owned by the extension.
type PostgresNodeAllocations struct{ DB *sql.DB }

func (p PostgresNodeAllocations) WithNodeAllocations(ctx context.Context, tenantID string, dispatch func(NodeGrants) error) error {
	tx, err := p.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin node allocation read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock_shared(hashtext('rlark.node-scheduling.v1'))"); err != nil {
		return fmt.Errorf("lock node allocations: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT resource_name, bool_and(NOT exclusive OR tenant_id = $1)
     AND bool_or(tenant_id = $1 AND schedulable) FROM rlark_node_scheduling_v1
     WHERE exclusive OR (tenant_id = $1 AND schedulable) GROUP BY resource_name`, tenantID)
	if err != nil {
		return fmt.Errorf("read node allocations: %w", err)
	}
	grants := make(NodeGrants)
	for rows.Next() {
		var name string
		var allow bool
		if err := rows.Scan(&name, &allow); err != nil {
			return errors.Join(err, rows.Close())
		}
		grants[name] = allow
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if err := dispatch(grants); err != nil {
		return err
	}
	return tx.Commit()
}
