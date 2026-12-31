package db

import (
	"context"
	"errors"

	"github.com/uptrace/bun"
)

// TODO(compat): Migration 3 preserves the Gateway owner_id/key_name layout
// for upgrades from schema 2 and empty-table downgrades from schema 4.
// Retire this bridge when supported migration paths no longer traverse schema 3.
// Core runtime code must never use these columns to infer ownership.
func ensurePersonalSSHKeySchema(ctx context.Context, db bun.IDB) error {
	var current bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM pg_attribute WHERE attrelid='ssh_user_keys'::regclass AND attname='record_id' AND NOT attisdropped)").Scan(&current); err != nil || current {
		return err
	}
	for _, stmt := range []string{
		"ALTER TABLE ssh_user_keys ADD COLUMN IF NOT EXISTS owner_id varchar NOT NULL DEFAULT '', ADD COLUMN IF NOT EXISTS key_name varchar NOT NULL DEFAULT ''",
		"CREATE UNIQUE INDEX IF NOT EXISTS idx_ssh_keys_personal_name ON ssh_user_keys (tenant_id, owner_id, key_name) WHERE owner_id <> ''",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error { return ensurePersonalSSHKeySchema(ctx, tx) })
	}, func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.ExecContext(ctx, "LOCK TABLE ssh_user_keys IN ACCESS EXCLUSIVE MODE"); err != nil {
				return err
			}
			var owned bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ssh_user_keys WHERE owner_id <> '')").Scan(&owned); err != nil {
				return err
			}
			if owned {
				return errors.New("personal SSH key ownership must be explicitly rolled back before schema downgrade")
			}
			_, err := tx.ExecContext(ctx, "ALTER TABLE ssh_user_keys DROP COLUMN owner_id, DROP COLUMN key_name")
			return err
		})
	})
}
