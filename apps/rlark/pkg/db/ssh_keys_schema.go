package db

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// CreateSSHUserKeysSchema creates the canonical table and indexes through the
// supplied database or transaction. Existing registrations keep their stable IDs.
func CreateSSHUserKeysSchema(ctx context.Context, db bun.IDB) error {
	if _, err := db.NewCreateTable().Model((*SSHKeyModel)(nil)).IfNotExists().Exec(ctx); err != nil {
		return fmt.Errorf("create SSH key table: %w", err)
	}
	for _, statement := range []string{
		`CREATE INDEX IF NOT EXISTS idx_ssh_user_keys_user_added_at ON ssh_user_keys ("user", added_at)`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_user_keys_added_at ON ssh_user_keys (added_at)`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("create SSH key index: %w", err)
		}
	}
	if err := EnsureSSHKeyTenantSchema(ctx, db); err != nil {
		return err
	}
	return ensureSSHPolicySchema(ctx, db)
}

// EnsureSSHKeyTenantSchema attributes registrations from the unscoped table to
// the default tenant. It is also used by the Server's transactional legacy import.
func EnsureSSHKeyTenantSchema(ctx context.Context, db bun.IDB) error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS ssh_key_imports(name TEXT PRIMARY KEY)`,
		`ALTER TABLE ssh_user_keys ADD COLUMN IF NOT EXISTS tenant_id VARCHAR NOT NULL DEFAULT 'default'`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_user_keys_tenant_id ON ssh_user_keys (tenant_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_user_keys_tenant_subject ON ssh_user_keys (tenant_id, "user")`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("scope SSH key registrations: %w", err)
		}
	}
	return nil
}
