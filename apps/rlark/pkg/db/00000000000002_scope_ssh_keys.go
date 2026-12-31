package db

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			return EnsureSSHKeyTenantSchema(ctx, tx)
		})
	}, func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			// Fence concurrent registration until ownership is verified and the
			// column is removed. Unscoped binaries must never see another tenant's keys.
			if _, err := tx.ExecContext(ctx, "LOCK TABLE ssh_user_keys IN ACCESS EXCLUSIVE MODE"); err != nil {
				return err
			}
			var scoped bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM ssh_user_keys WHERE tenant_id <> 'default')").Scan(&scoped); err != nil {
				return err
			}
			if scoped {
				return fmt.Errorf("cannot roll back SSH key ownership while non-default tenant registrations exist")
			}
			_, err := tx.ExecContext(ctx, "ALTER TABLE ssh_user_keys DROP COLUMN tenant_id")
			return err
		})
	})
}
