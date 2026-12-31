// Package directoryschema owns shared account and credential definitions.
package directoryschema

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// UsernameIndex enforces the global directory name after migrations.
const UsernameIndex = `CREATE UNIQUE INDEX IF NOT EXISTS idx_users_directory_username ON users (username)`

var directoryTables = []string{
	`CREATE TABLE IF NOT EXISTS "users" (
		"id" VARCHAR NOT NULL,
		"username" VARCHAR NOT NULL,
		"login_tenant_id" VARCHAR,
		"username_changed_at" TIMESTAMPTZ,
		"display_name" VARCHAR,
		"platform_role" VARCHAR NOT NULL,
		"status" VARCHAR NOT NULL,
		"created_at" TIMESTAMPTZ NOT NULL,
		"updated_at" TIMESTAMPTZ NOT NULL,
		PRIMARY KEY ("id")
	)`,
	`CREATE TABLE IF NOT EXISTS "user_credentials" (
		"subject_id" VARCHAR NOT NULL,
		"password_hash" VARCHAR NOT NULL,
		"must_change_password" BOOLEAN NOT NULL DEFAULT false,
		"updated_at" TIMESTAMPTZ NOT NULL,
		PRIMARY KEY ("subject_id")
	)`,
	`ALTER TABLE users ADD COLUMN IF NOT EXISTS username_changed_at TIMESTAMPTZ`,
	`ALTER TABLE users ADD COLUMN IF NOT EXISTS login_tenant_id VARCHAR`,
}

// CreateTables defines accounts and credentials for both directory providers.
// Tenant migration must copy historical membership names before indexing users.
func CreateTables(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range directoryTables {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create directory: %w", err)
		}
	}
	return nil
}

// CreateStandalone initializes a fresh directory without historical tenant aliases.
func CreateStandalone(ctx context.Context, tx *sql.Tx) error {
	if err := CreateTables(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, UsernameIndex); err != nil {
		return fmt.Errorf("index directory: %w", err)
	}
	return nil
}

// Seed inserts reserved accounts without rewriting existing credentials.
// A standalone import supplies stored hashes. With nil hashes the Gateway
// seeds credentials separately through SeedCredential on its runtime connection.
func Seed(ctx context.Context, tx *sql.Tx, hashes map[string]string) error {
	now := time.Now().UTC()
	users := []struct{ id, username, displayName, role string }{
		{tenant.ReservedAdminUserID, "admin", "Administrator", "admin"},
		{tenant.ReservedUserUserID, "user", "User", "user"},
	}
	for _, u := range users {
		if hashes != nil && hashes[u.username] == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO users (id, username, display_name, platform_role, status, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)
			 ON CONFLICT (id) DO NOTHING`,
			u.id, u.username, u.displayName, u.role, string(tenant.UserStatusActive), now, now,
		); err != nil {
			return fmt.Errorf("seed reserved user %s: %w", u.username, err)
		}

		if hashes != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO user_credentials(subject_id,password_hash,must_change_password,updated_at)
			    VALUES($1,$2,false,now()) ON CONFLICT (subject_id) DO NOTHING`, u.id, hashes[u.username]); err != nil {
				return fmt.Errorf("seed credential: %w", err)
			}
		}
	}
	return nil
}
