package security

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	coredb "github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"
	"golang.org/x/crypto/ssh"
)

type PostgresKeys struct{ db *bun.DB }

func NewPostgresKeys(db *bun.DB) *PostgresKeys { return &PostgresKeys{db: db} }

type keyRow = coredb.SSHKeyModel

func rowKey(r keyRow) (Key, error) {
	input := CreateKey{LoginName: r.LoginName, PublicKey: r.PublicKey, ManagedBy: r.ManagedBy, ManagerRef: r.ManagerRef, ManagerConfig: json.RawMessage(r.ManagerConfig)}
	d := json.NewDecoder(strings.NewReader(r.AccessPolicy))
	d.DisallowUnknownFields()
	if !json.Valid([]byte(r.AccessPolicy)) || d.Decode(&input.AccessPolicy) != nil {
		return Key{}, ErrInvalid
	}
	k, err := buildKey(r.TenantID, r.RecordID, input, r.AddedAt)
	if err != nil || r.Version == "" || r.RecordID == "" || (r.Fingerprint != "" && r.Fingerprint != k.Status.Fingerprint) {
		return Key{}, ErrInvalid
	}
	k.Version = r.Version
	k.UpdatedAt = r.UpdatedAt.UTC()
	if r.LastAuthenticatedAt != nil {
		at := r.LastAuthenticatedAt.UTC()
		k.Status.LastAuthenticatedAt = &at
		k.Status.LastAuthenticatedIP = r.LastAuthenticatedIP
	}
	return *k, nil
}

func keyToRow(k Key) (*keyRow, error) {
	policy, err := json.Marshal(k.AccessPolicy)
	if err != nil {
		return nil, err
	}
	return &keyRow{TenantID: k.TenantID, RecordID: k.ID, Version: k.Version, LoginName: k.LoginName, PublicKey: k.PublicKey, ManagedBy: k.ManagedBy, ManagerRef: k.ManagerRef, ManagerConfig: string(k.ManagerConfig), AccessPolicy: string(policy), AddedAt: k.CreatedAt, UpdatedAt: k.UpdatedAt, Fingerprint: k.Status.Fingerprint, LastAuthenticatedAt: k.Status.LastAuthenticatedAt, LastAuthenticatedIP: k.Status.LastAuthenticatedIP}, nil
}

func storeError(err error) error {
	var pg pgdriver.Error
	if errors.As(err, &pg) && pg.Field('C') == "23505" {
		return ErrConflict
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Initialize backfills parsed fingerprints and imports legacy Secrets in the
// same transaction as the migration marker. A failure rolls back the claim.
func (s *PostgresKeys) Initialize(ctx context.Context, load func(context.Context, bool) (map[string][]Key, error)) error {
	if load == nil {
		return ErrInvalid
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(72757461726778)`); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT to_regclass('ssh_user_keys') IS NOT NULL`).Scan(&exists); err != nil {
			return err
		}
		if err := coredb.CreateSSHUserKeysSchema(ctx, tx); err != nil {
			return err
		}
		var old []keyRow
		if err := tx.NewSelect().Model(&old).Where("fingerprint = ''").Scan(ctx); err != nil {
			return err
		}
		for _, r := range old {
			key, err := rowKey(r)
			if err != nil {
				return fmt.Errorf("invalid SSH registration %s in %s: %w", r.RecordID, r.TenantID, err)
			}
			if _, err := tx.ExecContext(ctx, "UPDATE ssh_user_keys SET fingerprint=? WHERE id=?", key.Status.Fingerprint, r.ID); err != nil {
				return storeError(err)
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO ssh_key_imports (name) VALUES ('tenant-secrets-v1') ON CONFLICT DO NOTHING`)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		scopes, err := load(ctx, !exists)
		if err != nil {
			return err
		}
		ids := make([]string, 0, len(scopes))
		for id := range scopes {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, scope := range ids {
			if !tenant.ValidID(scope) || (exists && scope == tenant.DefaultID) {
				return ErrInvalid
			}
			keys := scopes[scope]
			if len(keys) == 0 {
				continue
			}
			occupied, err := tx.NewSelect().Model((*keyRow)(nil)).Where("tenant_id=?", scope).Exists(ctx)
			if err != nil {
				return err
			}
			if occupied {
				return ErrConflict
			}
			for _, old := range keys {
				if old.TenantID != "" && old.TenantID != scope {
					return ErrConflict
				}
				if old.ID == "" {
					old.ID = "sk-" + uuid.NewString()
				}
				k, err := buildKey(scope, old.ID, old.Input(), old.CreatedAt)
				if err != nil {
					return err
				}
				if old.Status.Fingerprint != "" {
					if old.Status.Fingerprint != k.Status.Fingerprint || old.Status.KeyType != k.Status.KeyType {
						return ErrInvalid
					}
					k.Status = old.Status
					k.UpdatedAt = old.UpdatedAt
				}
				if err := insertKey(ctx, tx, *k); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func insertKey(ctx context.Context, db bun.IDB, k Key) error {
	row, err := keyToRow(k)
	if err != nil {
		return err
	}
	_, err = db.NewInsert().Model(row).Exec(ctx)
	return storeError(err)
}

func (s *PostgresKeys) Create(ctx context.Context, scope string, input CreateKey) (*Key, error) {
	k, err := buildKey(scope, "sk-"+uuid.NewString(), input, time.Now().Truncate(time.Microsecond))
	if err != nil {
		return nil, err
	}
	return k, insertKey(ctx, s.db, *k)
}

func (s *PostgresKeys) ListPublicKeys(ctx context.Context, scope, login string, limit, offset int) (*PublicKeyPage, error) {
	if !tenant.ValidID(scope) || limit < 1 || limit > 500 || offset < 0 {
		return nil, ErrInvalid
	}
	p := &PublicKeyPage{Items: []Key{}, Limit: limit, Offset: offset}
	err := s.db.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(ctx context.Context, tx bun.Tx) error {
		var rows []keyRow
		q := tx.NewSelect().Model(&rows).Where("tenant_id=?", scope)
		if login != "" {
			q = q.Where(`"user"=?`, login)
		}
		var err error
		p.Total, err = q.Order("id ASC").Limit(limit).Offset(offset).ScanAndCount(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			k, err := rowKey(row)
			if err != nil {
				return err
			}
			p.Items = append(p.Items, k)
		}
		p.HasMore = offset < p.Total-len(p.Items)
		return nil
	})
	return p, err
}

func readKey(ctx context.Context, db bun.IDB, scope, id string, lock bool) (*Key, error) {
	if !tenant.ValidID(scope) || !strings.Contains(id, "-") {
		return nil, ErrInvalid
	}
	var r keyRow
	q := db.NewSelect().Model(&r).Where("tenant_id=? AND record_id=?", scope, id)
	if lock {
		q = q.For("UPDATE")
	}
	if err := q.Scan(ctx); err != nil {
		return nil, storeError(err)
	}
	k, err := rowKey(r)
	return &k, err
}

func (s *PostgresKeys) GetPublicKey(ctx context.Context, scope, id string) (*Key, error) {
	return readKey(ctx, s.db, scope, id, false)
}

func (s *PostgresKeys) Update(ctx context.Context, scope, id, version string, input CreateKey) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		current, err := readKey(ctx, tx, scope, id, true)
		if err != nil {
			return err
		}
		k, err := replaceKey(*current, version, input)
		if err != nil {
			return err
		}
		row, err := keyToRow(*k)
		if err != nil {
			return err
		}
		_, err = tx.NewUpdate().Model(row).ExcludeColumn("id", "record_id", "tenant_id", "added_at").Where("tenant_id=? AND record_id=?", scope, id).Exec(ctx)
		return storeError(err)
	})
}

func (s *PostgresKeys) DeletePublicKey(ctx context.Context, scope, id, version string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		k, err := readKey(ctx, tx, scope, id, true)
		if err != nil {
			return err
		}
		if k.Version != version {
			return ErrConflict
		}
		_, err = tx.NewDelete().Model((*keyRow)(nil)).Where("tenant_id=? AND record_id=?", scope, id).Exec(ctx)
		return err
	})
}

func (s *PostgresKeys) Authenticate(ctx context.Context, scope, login string, pk ssh.PublicKey) (string, error) {
	if !tenant.ValidID(scope) || !ValidLogin(login) || pk == nil {
		return "", ErrInvalid
	}
	var r keyRow
	err := s.db.NewSelect().Model(&r).Where(`tenant_id=? AND "user"=? AND fingerprint=?`, scope, login, ssh.FingerprintSHA256(pk)).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	k, err := rowKey(r)
	if err != nil {
		return "", err
	}
	return matchKey([]Key{k}, login, pk)
}

func (s *PostgresKeys) RecordAuthentication(ctx context.Context, scope, id, fp string, at time.Time, ip string) error {
	if !tenant.ValidID(scope) || net.ParseIP(ip) == nil || at.IsZero() {
		return ErrInvalid
	}
	_, err := s.db.ExecContext(ctx, `UPDATE ssh_user_keys SET last_authenticated_at=?, last_authenticated_ip=? WHERE tenant_id=? AND record_id=? AND fingerprint=? AND (last_authenticated_at IS NULL OR last_authenticated_at < ?)`, at.UTC(), ip, scope, id, fp, at.UTC())
	return err
}
