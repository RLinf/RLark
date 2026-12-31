package db

import (
	"context"
	"errors"

	"github.com/uptrace/bun"
)

// TODO(compat): Only the upgrade to schema 4 may translate pre-policy rows
// (legacy notes and schema 3 ownership) into Gateway v1alpha1 configuration.
// Remove that conversion when all supported upgrade sources have schema 4
// or later. Core runtime code must never interpret the account: prefix or
// Gateway JSON. Imported keys have no selectors until a manager sets them.
func ensureSSHPolicySchema(ctx context.Context, db bun.IDB) error {
	for _, stmt := range []string{
		`ALTER TABLE ssh_user_keys
 ADD COLUMN IF NOT EXISTS record_id text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS version text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS managed_by text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS manager_ref text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS manager_config text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS access_policy text NOT NULL DEFAULT '{}',
 ADD COLUMN IF NOT EXISTS updated_at timestamptz,
 ADD COLUMN IF NOT EXISTS fingerprint text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS last_authenticated_at timestamptz,
 ADD COLUMN IF NOT EXISTS last_authenticated_ip text NOT NULL DEFAULT ''`,
		`ALTER TABLE ssh_user_keys DROP CONSTRAINT IF EXISTS ssh_user_keys_user_key`,
		`DO $migration$
 BEGIN
 IF EXISTS(SELECT FROM pg_attribute WHERE attrelid='ssh_user_keys'::regclass AND attname='owner_id' AND NOT attisdropped) THEN
  UPDATE ssh_user_keys SET
   managed_by='rlark-gateway', manager_ref=key_name,
   manager_config=json_build_object('apiVersion','gateway.rlark.io/v1alpha1','ownerID',owner_id,'name',key_name,'alias',"user",'notes',notes,'access',json_build_object('login','authorizedKeys','forward','none'))::text,
   "user"='account:'||owner_id
  WHERE owner_id<>'' AND key_name<>'' AND record_id='';
  ALTER TABLE ssh_user_keys DROP COLUMN owner_id, DROP COLUMN key_name;
 END IF;
 IF EXISTS(SELECT FROM pg_attribute WHERE attrelid='ssh_user_keys'::regclass AND attname='notes' AND NOT attisdropped) THEN
  UPDATE ssh_user_keys SET managed_by='legacy-unverified',
    manager_config=json_build_object('alias',"user",'notes',notes)::text
    WHERE record_id='' AND managed_by='';
  ALTER TABLE ssh_user_keys DROP COLUMN notes;
 END IF;
 END $migration$`,
		`UPDATE ssh_user_keys SET record_id='sk-'||id,version='import-sk-'||id,updated_at=added_at WHERE record_id=''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_ssh_record ON ssh_user_keys(tenant_id, record_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_ssh_material ON ssh_user_keys(tenant_id, fingerprint) WHERE fingerprint<>''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_ssh_manager_ref ON ssh_user_keys(tenant_id, managed_by, "user", manager_ref) WHERE manager_ref<>''`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error { return ensureSSHPolicySchema(ctx, tx) })
	}, func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.ExecContext(ctx, "LOCK TABLE ssh_user_keys IN ACCESS EXCLUSIVE MODE"); err != nil {
				return err
			}
			var populated bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM ssh_user_keys)").Scan(&populated); err != nil {
				return err
			}
			if populated {
				return errors.New("restore the verified pre-policy SSH backup before running a legacy server")
			}
			_, err := tx.ExecContext(ctx, `ALTER TABLE ssh_user_keys DROP COLUMN record_id,DROP COLUMN version,DROP COLUMN managed_by,
     DROP COLUMN manager_ref,DROP COLUMN manager_config,DROP COLUMN access_policy,DROP COLUMN updated_at,
     DROP COLUMN fingerprint,DROP COLUMN last_authenticated_at,DROP COLUMN last_authenticated_ip,
     ADD COLUMN IF NOT EXISTS notes text, ADD COLUMN IF NOT EXISTS last_used_at timestamptz`)
			if err != nil {
				return err
			}
			return ensurePersonalSSHKeySchema(ctx, tx)
		})
	})
}
