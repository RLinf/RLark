// Package tenantstore owns the Gateway tenancy schema and its SQL. It is part
// of the Gateway extension database and never touches core resource tables.
package tenantstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/directoryschema"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// schemaLockKey serializes tenancy schema initialization across replicas. It is
// distinct from the application settings lock so the two initializers cannot
// block each other.
const schemaLockKey = 72757461726779

// tablesWithoutForeignKeys are created first because later tables reference
// tenants(id). Audit rows and usage bindings deliberately carry no foreign key
// so they survive tenant deletion handling in the store layer.
var tablesWithoutForeignKeys = []string{

	`CREATE TABLE IF NOT EXISTS "tenants" (
		"id" VARCHAR NOT NULL,
		"display_name" VARCHAR NOT NULL,
		"description" VARCHAR,
		"status" VARCHAR NOT NULL,
		"status_reason" VARCHAR,
		"settings" jsonb NOT NULL DEFAULT '{}',
		"created_by" VARCHAR NOT NULL,
		"parent_id" VARCHAR,
		"created_at" TIMESTAMPTZ NOT NULL,
		"updated_at" TIMESTAMPTZ NOT NULL,
		"suspended_at" TIMESTAMPTZ,
		"deleting_at" TIMESTAMPTZ,
		"deleted_at" TIMESTAMPTZ,
		"revision" BIGINT NOT NULL DEFAULT 1,
		PRIMARY KEY ("id")
	)`,
	`CREATE TABLE IF NOT EXISTS "user_tenant_preferences" (
		"subject_id" VARCHAR NOT NULL,
		"default_tenant_id" VARCHAR,
		"last_tenant_id" VARCHAR,
		"updated_at" TIMESTAMPTZ NOT NULL,
		PRIMARY KEY ("subject_id")
	)`,
	`CREATE TABLE IF NOT EXISTS "tenant_events" (
		"id" BIGSERIAL NOT NULL,
		"tenant_id" VARCHAR NOT NULL,
		"type" VARCHAR NOT NULL,
		"actor" VARCHAR,
		"payload" jsonb,
		"occurred_at" TIMESTAMPTZ NOT NULL,
		PRIMARY KEY ("id")
	)`,
	`CREATE TABLE IF NOT EXISTS "resource_usage_bindings" (
		"id" VARCHAR NOT NULL,
		"resource_kind" VARCHAR NOT NULL,
		"resource_name" VARCHAR NOT NULL,
		"tenant_id" VARCHAR NOT NULL,
		"binding_type" VARCHAR NOT NULL,
		"allowed_operations" VARCHAR[] NOT NULL,
		"expires_at" TIMESTAMPTZ,
		"created_by" VARCHAR,
		"created_at" TIMESTAMPTZ NOT NULL,
		PRIMARY KEY ("id")
	)`,
}

// tablesWithTenantForeignKey reference tenants(id); deleting a tenant removes
// its memberships and quotas.
var tablesWithTenantForeignKey = []string{
	`CREATE TABLE IF NOT EXISTS "tenant_memberships" (
		"id" VARCHAR NOT NULL,
		"tenant_id" VARCHAR NOT NULL,
		"subject_id" VARCHAR NOT NULL,
		"subject_type" VARCHAR NOT NULL,
		"username" VARCHAR,
		"roles" VARCHAR[] NOT NULL,
		"status" VARCHAR NOT NULL,
		"joined_at" TIMESTAMPTZ,
		"created_at" TIMESTAMPTZ NOT NULL,
		"updated_at" TIMESTAMPTZ NOT NULL,
		"revision" BIGINT NOT NULL DEFAULT 1,
		PRIMARY KEY ("id"),
		FOREIGN KEY ("tenant_id") REFERENCES "tenants" ("id") ON DELETE CASCADE
	)`,
	`CREATE TABLE IF NOT EXISTS "tenant_quotas" (
		"tenant_id" VARCHAR NOT NULL,
		"resource" VARCHAR NOT NULL,
		"limit_value" BIGINT NOT NULL,
		"created_at" TIMESTAMPTZ NOT NULL,
		"updated_at" TIMESTAMPTZ NOT NULL,
		PRIMARY KEY ("tenant_id", "resource"),
		FOREIGN KEY ("tenant_id") REFERENCES "tenants" ("id") ON DELETE CASCADE
	)`,
}

var accountSchemaUpdates = []string{
	`CREATE INDEX IF NOT EXISTS idx_tenant_display_name_lookup ON tenants (lower(display_name))`,
	`ALTER TABLE tenant_memberships ADD COLUMN IF NOT EXISTS username VARCHAR`,
	// Read all historical membership names before assigning unique directory names.
	// External subjects absent from the local directory have no password login here.
	`UPDATE tenant_memberships m SET username = u.username FROM users u
	 WHERE m.username IS NULL AND m.subject_type = 'User' AND m.subject_id = u.id`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_memberships_tenant_username
	 ON tenant_memberships (tenant_id, username) WHERE username IS NOT NULL`,
	// Preserve the pre-scoping account's global name, or the oldest scoped
	// account's when all are scoped. IDs, credentials and cooldowns stay intact.
	// The preceding ALTER TABLE fences concurrent writes until commit.
	`DO $migration$
	DECLARE
	  subject record;
	  suffix bigint := 0;
	  candidate text;
	BEGIN
	  IF to_regclass('idx_users_directory_username') IS NOT NULL THEN RETURN; END IF;
	  FOR subject IN SELECT id FROM (
	    SELECT id, row_number() OVER (
	      PARTITION BY username ORDER BY (login_tenant_id IS NOT NULL), created_at, id
	    ) AS position FROM users
	  ) ranked WHERE position > 1 ORDER BY id LOOP
	    LOOP
	      suffix := suffix + 1;
	      candidate := 'account_' || suffix;
	      EXIT WHEN NOT EXISTS (SELECT 1 FROM users WHERE username = candidate);
	    END LOOP;
	    UPDATE users SET username = candidate WHERE id = subject.id;
	  END LOOP;
	END $migration$`,
	directoryschema.UsernameIndex,
	`DROP INDEX IF EXISTS idx_users_global_name`,
	`DROP INDEX IF EXISTS idx_users_tenant_name`,
}

// indexStatements are created after the tables. The partial indexes encode
// invariants the store would otherwise have to enforce with read-check-write.
func indexStatements() []string {
	return []string{

		`CREATE INDEX IF NOT EXISTS idx_tenants_status ON tenants (status)`,
		`CREATE INDEX IF NOT EXISTS idx_tenants_created_at ON tenants (created_at)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_memberships_tenant_subject ON tenant_memberships (tenant_id, subject_id)`,
		`CREATE INDEX IF NOT EXISTS idx_memberships_subject ON tenant_memberships (subject_id, status)`,
		// Backs the last-owner guard: counting Active owners is a hot path on
		// every member mutation.
		`CREATE INDEX IF NOT EXISTS idx_memberships_owner ON tenant_memberships (tenant_id) WHERE '` + tenant.RoleTenantOwner + `' = ANY(roles) AND status = 'Active'`,
		`CREATE INDEX IF NOT EXISTS idx_tenant_events_tenant_time ON tenant_events (tenant_id, occurred_at DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_bindings_resource_tenant ON resource_usage_bindings (resource_kind, resource_name, tenant_id)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_bindings_tenant ON resource_usage_bindings (tenant_id, resource_kind)`,
		// At most one exclusive binding per resource, enforced by the database.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_bindings_exclusive ON resource_usage_bindings (resource_kind, resource_name) WHERE binding_type = 'exclusive'`,
	}
}

var domainSchemaUpdates = []string{
	`CREATE TABLE IF NOT EXISTS domain_cidr_pool(cidr cidr PRIMARY KEY, assigned_tenant_id varchar UNIQUE,assigned_at timestamptz, EXCLUDE USING gist (cidr inet_ops WITH &&))`,
	`ALTER TABLE tenants ADD COLUMN IF NOT EXISTS domain_conditions jsonb NOT NULL DEFAULT '[]'`,
}

// Initialize creates the tenancy schema and seed rows in one transaction.
// Existing databases receive idempotent compatibility updates without re-seeding.
func Initialize(ctx context.Context, db *sql.DB) error {
	return InitializeWithNodeReader(ctx, db, "")
}

var readerRole = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// InitializeWithNodeReader grants a configured role access to the scheduling
// view in the same transaction that creates or upgrades the tenancy schema.
func InitializeWithNodeReader(ctx context.Context, db *sql.DB, reader string) (initErr error) {
	if reader != "" && (!readerRole.MatchString(reader) || reader == "public") {
		return fmt.Errorf("invalid node allocation reader role")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tenancy initialization: %w", err)
	}
	defer func() {
		// Commit or cancellation may have already completed the transaction.
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			initErr = errors.Join(initErr, fmt.Errorf("rollback tenancy initialization: %w", err))
		}
	}()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, schemaLockKey); err != nil {
		return fmt.Errorf("lock tenancy initialization: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS tenant_data_migrations (
		name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("initialize tenant migration records: %w", err)
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('tenants') IS NOT NULL`).Scan(&exists); err != nil {
		return fmt.Errorf("inspect tenancy schema: %w", err)
	}
	if err := directoryschema.CreateTables(ctx, tx); err != nil {
		return err
	}
	if exists {
		for _, stmt := range accountSchemaUpdates {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("upgrade account schema: %w", err)
			}
		}
		// Only the reserved subject in the built-in tenant was seeded as a platform
		// owner. Account records, credentials and audit history have separate lifecycles.
		if _, err := tx.ExecContext(ctx,
			"DELETE FROM tenant_memberships WHERE tenant_id = $1 AND subject_id = $2 AND subject_type = $3",
			tenant.DefaultID, tenant.ReservedAdminUserID, string(tenant.SubjectTypeUser)); err != nil {
			return fmt.Errorf("remove reserved platform membership: %w", err)
		}
		if err := upgradeDomainSchema(ctx, tx); err != nil {
			return err
		}
		return ensureNodeSchedulingView(ctx, tx, reader)
	}

	for _, stmt := range append(append([]string{}, tablesWithoutForeignKeys...), tablesWithTenantForeignKey...) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create tenancy schema: %w", err)
		}
	}
	for _, stmt := range append(indexStatements(), accountSchemaUpdates...) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create tenancy index: %w", err)
		}
	}
	if err := upgradeDomainSchema(ctx, tx); err != nil {
		return err
	}
	if err := seed(ctx, tx); err != nil {
		return err
	}
	return ensureNodeSchedulingView(ctx, tx, reader)
}

// The extension owns the projection. Its columns and lock protocol are the only
// allocation storage contracts consumed by the controller manager.
func ensureNodeSchedulingView(ctx context.Context, tx *sql.Tx, reader string) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT to_regclass('rlark_node_scheduling_v1') IS NOT NULL").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, `CREATE VIEW rlark_node_scheduling_v1 AS
   SELECT resource_name, tenant_id, binding_type = 'exclusive' AS exclusive,
          'schedule' = ANY(allowed_operations) AS schedulable
   FROM resource_usage_bindings WHERE resource_kind = 'Node'
   AND (expires_at IS NULL OR expires_at > statement_timestamp())`); err != nil {
			return fmt.Errorf("create node scheduling projection: %w", err)
		}
	}
	if reader != "" {
		// PostgreSQL does not accept a parameter in an identifier position.
		// reader has already passed the restricted identifier check.
		if _, err := tx.ExecContext(ctx, `GRANT SELECT ON rlark_node_scheduling_v1 TO "`+reader+`"`); err != nil {
			return fmt.Errorf("grant node scheduling view access: %w", err)
		}
	}
	return tx.Commit()
}

func upgradeDomainSchema(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range domainSchemaUpdates {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("upgrade tenant domain schema: %w", err)
		}
	}
	return nil
}

// seed inserts the default tenant and the two reserved accounts mapped from the
// legacy Secret-based identities. Existing resources are not relabelled: a
// missing tenant label already reads as the default tenant through the core
// label expression.
func seed(ctx context.Context, tx *sql.Tx) error {
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO tenants (id, display_name, description, status, settings, created_by, created_at, updated_at, revision)
		 VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7, $8, 1)
		 ON CONFLICT DO NOTHING`,
		tenant.DefaultID, "Default", "Built-in default tenant for pre-existing resources",
		string(tenant.StatusActive), "{}", tenant.ReservedAdminUserID, now, now,
	); err != nil {
		return fmt.Errorf("seed default tenant: %w", err)
	}

	if err := directoryschema.Seed(ctx, tx, nil); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO tenant_memberships (id, tenant_id, subject_id, subject_type, roles, status, joined_at, created_at, updated_at, revision, username)
		 VALUES ($1, $2, $3, $4, ARRAY[$5::text], $6, $7, $7, $7, 1, 'user')
		 ON CONFLICT DO NOTHING`,
		tenant.NewID(tenant.MembershipIDPrefix), tenant.DefaultID, tenant.ReservedUserUserID,
		string(tenant.SubjectTypeUser), tenant.RoleMember, string(tenant.MembershipStatusActive), now,
	); err != nil {
		return fmt.Errorf("seed default membership: %w", err)
	}
	return nil
}
