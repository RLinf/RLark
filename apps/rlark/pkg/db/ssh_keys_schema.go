package db

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// CreateSSHUserKeysSchema creates the canonical table and indexes through the
// supplied database or transaction. It does not import or rewrite key data.
func CreateSSHUserKeysSchema(ctx context.Context, db bun.IDB) error {
	if _, err := db.NewCreateTable().Model((*SSHUserKeyModel)(nil)).IfNotExists().Exec(ctx); err != nil {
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
	return nil
}
