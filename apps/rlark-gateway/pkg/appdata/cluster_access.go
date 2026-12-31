package appdata

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"
	ca "github.com/rlinf/rlark/apps/rlark-gateway/pkg/clusteraccess"
)

// InitializeClusterAccess installs the optional schema independently of login.
func (s *Store) InitializeClusterAccess(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		`SELECT pg_advisory_xact_lock(72757461726778)`,
		`CREATE TABLE IF NOT EXISTS cluster_access_credentials (
 id uuid PRIMARY KEY,cluster_uid text NOT NULL,content bytea NOT NULL CHECK(octet_length(content) BETWEEN 1 AND 1048576),
 type text NOT NULL DEFAULT 'kubeconfig' CHECK(type='kubeconfig'),format_version integer NOT NULL DEFAULT 1 CHECK(format_version=1),
 revision bigint NOT NULL DEFAULT 1, created_at timestamptz NOT NULL DEFAULT now(),updated_at timestamptz NOT NULL DEFAULT now(), UNIQUE(id,cluster_uid))`,
		`CREATE TABLE IF NOT EXISTS cluster_access_profiles (
 id uuid PRIMARY KEY, cluster_uid text UNIQUE NOT NULL, cluster_id text NOT NULL, agent_namespace text NOT NULL,
 access_mode text NOT NULL DEFAULT 'relay' CHECK(access_mode IN ('relay','direct')),
 credential_id uuid UNIQUE NOT NULL, FOREIGN KEY(credential_id,cluster_uid) REFERENCES cluster_access_credentials(id,cluster_uid) ON DELETE RESTRICT,
 revision bigint NOT NULL DEFAULT 1 CHECK(revision>0),created_at timestamptz NOT NULL DEFAULT now(),updated_at timestamptz NOT NULL DEFAULT now())`,
		`ALTER TABLE cluster_access_profiles ADD COLUMN IF NOT EXISTS orphaned_at timestamptz`,
		`CREATE TABLE IF NOT EXISTS cluster_access_changes (
 event_id uuid PRIMARY KEY, recorded_at timestamptz NOT NULL DEFAULT now(), actor text NOT NULL,
 request_id text NOT NULL, cluster_uid text NOT NULL, profile_id uuid NOT NULL, revision bigint NOT NULL,
 operation text NOT NULL, access_mode text NOT NULL)`,
	} {
		if _, err = tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const profileColumns = `id::text,cluster_id,cluster_uid,agent_namespace,access_mode,revision`

func scanProfile(row *sql.Row) (ca.Profile, error) {
	var p ca.Profile
	err := row.Scan(&p.ID, &p.Name, &p.UID, &p.Namespace, &p.Mode, &p.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ca.Profile{}, nil
	}
	return p, err
}

// Lookup does not read the credential table.
func (s *Store) Lookup(ctx context.Context, uid string) (ca.Profile, error) {
	return scanProfile(s.db.QueryRowContext(ctx, `SELECT `+profileColumns+` FROM cluster_access_profiles WHERE cluster_uid=$1`, uid))
}

// Credential loads the exact version selected by the caller.
func (s *Store) Credential(ctx context.Context, p ca.Profile) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT c.content FROM cluster_access_profiles p JOIN cluster_access_credentials c ON c.id=p.credential_id AND c.cluster_uid=p.cluster_uid WHERE p.id=$1 AND p.cluster_uid=$2 AND p.revision=$3 AND c.type='kubeconfig' AND c.format_version=1`, p.ID, p.UID, p.Revision).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ca.ErrConflict
	}
	return data, err
}

// Save updates the mode or replaces the credential under one instance lock.
func (s *Store) Save(ctx context.Context, p ca.Profile, m ca.Mode, data []byte) (ca.Profile, error) {
	return s.changeAccess(ctx, p, m, data, false)
}

// Delete removes both rows atomically.
func (s *Store) Delete(ctx context.Context, p ca.Profile) error {
	_, err := s.changeAccess(ctx, p, "", nil, true)
	return err
}

func (s *Store) changeAccess(ctx context.Context, p ca.Profile, m ca.Mode, data []byte, remove bool) (ca.Profile, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return p, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 9812))`, p.UID); err != nil {
		return p, err
	}
	got, err := scanProfile(tx.QueryRowContext(ctx, `SELECT `+profileColumns+` FROM cluster_access_profiles WHERE cluster_uid=$1 FOR UPDATE`, p.UID))
	if err != nil {
		return p, err
	}
	if got.ID != "" && got != p || got.ID == "" && (p.ID != "" || p.Revision != 0) {
		return p, ca.ErrConflict
	}
	switch {
	case remove && p.ID != "":
		_, err = tx.ExecContext(ctx, `WITH removed AS (DELETE FROM cluster_access_profiles WHERE id=$1 RETURNING credential_id,cluster_uid) DELETE FROM cluster_access_credentials c USING removed r WHERE c.id=r.credential_id AND c.cluster_uid=r.cluster_uid`, p.ID)
	case remove:
	case p.ID == "":
		if len(data) == 0 || m != ca.Relay {
			return p, ca.ErrConflict
		}
		p.ID = uuid.NewString()
		p.Revision = 1
		p.Mode = m
		cid := uuid.NewString()
		if _, err = tx.ExecContext(ctx, `INSERT INTO cluster_access_credentials(id,cluster_uid,content) VALUES ($1,$2,$3)`, cid, p.UID, data); err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO cluster_access_profiles(id,cluster_uid,cluster_id,agent_namespace,credential_id) VALUES ($1,$2,$3,$4,$5)`, p.ID, p.UID, p.Name, p.Namespace, cid)
		}
	case data != nil || m != p.Mode:
		if data != nil {
			if _, err = tx.ExecContext(ctx, `UPDATE cluster_access_credentials SET content=$1,revision=revision+1,updated_at=now() WHERE id=(SELECT credential_id FROM cluster_access_profiles WHERE id=$2)`, data, p.ID); err != nil {
				return p, err
			}
		}
		p.Mode = m
		p.Revision++
		_, err = tx.ExecContext(ctx, `UPDATE cluster_access_profiles SET access_mode=$1,revision=revision+1,updated_at=now(),orphaned_at=NULL WHERE id=$2`, m, p.ID)
	}
	if err != nil {
		return p, err
	}
	if p.ID != "" && (remove || got != p) {
		op := "mode"
		if remove {
			op = "delete"
		} else if data != nil {
			op = "credential"
		}
		if err = recordChange(ctx, tx, p, op); err != nil {
			return p, err
		}
	}
	return p, tx.Commit()
}

func recordChange(ctx context.Context, tx *sql.Tx, p ca.Profile, op string) error {
	actor, request := ca.AuditIdentity(ctx)
	_, err := tx.ExecContext(ctx, `INSERT INTO cluster_access_changes(event_id,actor,request_id,cluster_uid,profile_id,revision,operation,access_mode) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, uuid.NewString(), actor, request, p.UID, p.ID, p.Revision, op, p.Mode)
	return err
}

// Profiles lists snapshots without loading credentials or holding rows during remote reads.
func (s *Store) Profiles(ctx context.Context) ([]ca.Profile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+profileColumns+` FROM cluster_access_profiles ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ca.Profile
	for rows.Next() {
		var p ca.Profile
		if err = rows.Scan(&p.ID, &p.Name, &p.UID, &p.Namespace, &p.Mode, &p.Revision); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ObserveProfile applies a successful authoritative observation. The database
// clock and row lock fence concurrent observations, edits and profile recreation.
func (s *Store) ObserveProfile(ctx context.Context, p ca.Profile, present bool) (bool, error) {
	if present {
		_, err := s.db.ExecContext(ctx, `UPDATE cluster_access_profiles SET orphaned_at=NULL WHERE id=$1 AND cluster_uid=$2 AND revision=$3 AND orphaned_at IS NOT NULL`, p.ID, p.UID, p.Revision)
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var expired bool
	err = tx.QueryRowContext(ctx, `UPDATE cluster_access_profiles SET orphaned_at=coalesce(orphaned_at,now()) WHERE id=$1 AND cluster_uid=$2 AND revision=$3 RETURNING orphaned_at <= now()-interval '24 hours'`, p.ID, p.UID, p.Revision).Scan(&expired)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if expired {
		if _, err = tx.ExecContext(ctx, `WITH removed AS (DELETE FROM cluster_access_profiles WHERE id=$1 RETURNING credential_id,cluster_uid) DELETE FROM cluster_access_credentials c USING removed r WHERE c.id=r.credential_id AND c.cluster_uid=r.cluster_uid`, p.ID); err != nil {
			return false, err
		}
		if err = recordChange(ctx, tx, p, "reap"); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return expired, nil
}
