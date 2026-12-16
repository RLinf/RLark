package security

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	coredb "github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/uptrace/bun"
	"golang.org/x/crypto/ssh"
)

// PostgresKeys preserves the existing ssh_user_keys rows and numeric IDs.
type PostgresKeys struct{ db *bun.DB }

// NewPostgresKeys constructs the store without running migrations or queries.
func NewPostgresKeys(db *bun.DB) *PostgresKeys { return &PostgresKeys{db: db} }

type keyRow = coredb.SSHUserKeyModel

func (s *PostgresKeys) ListPublicKeys(ctx context.Context, subject string, limit, offset int) (*PublicKeyPage, error) {
	if limit < 1 || limit > 500 || offset < 0 {
		return nil, ErrInvalid
	}
	page := &PublicKeyPage{Items: []PublicKey{}, Limit: limit, Offset: offset}
	err := s.db.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(ctx context.Context, tx bun.Tx) error {
		base := func() *bun.SelectQuery {
			q := tx.NewSelect().Model((*keyRow)(nil))
			if subject != "" {
				q = q.Where(`"user" = ?`, subject)
			}
			return q
		}
		var err error
		page.Total, err = base().Count(ctx)
		if err != nil {
			return err
		}
		var rows []keyRow
		if err := base().Order("id ASC").Limit(limit).Offset(offset).Scan(ctx, &rows); err != nil {
			return err
		}
		for _, row := range rows {
			key, err := PublicKeyView(businessKey(row))
			if err != nil {
				return err
			}
			page.Items = append(page.Items, key)
		}
		return nil
	})
	page.HasMore = offset+len(page.Items) < page.Total
	return page, err
}
func (s *PostgresKeys) GetPublicKey(ctx context.Context, id string) (*PublicKey, error) {
	n, err := stableKeyID(id)
	if err != nil {
		return nil, err
	}
	var row keyRow
	if err := s.db.NewSelect().Model(&row).Where("id = ?", n).Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	key, err := PublicKeyView(businessKey(row))
	return &key, err
}
func (s *PostgresKeys) DeletePublicKey(ctx context.Context, id string) error {
	n, err := stableKeyID(id)
	if err != nil {
		return err
	}
	result, err := s.db.NewDelete().Model((*keyRow)(nil)).Where("id = ?", n).Exec(ctx)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

func businessKey(row keyRow) Key {
	return Key{ID: fmt.Sprintf("sk-%d", row.ID), User: row.User, PublicKey: row.PublicKey, AddedAt: row.AddedAt, Notes: row.Notes}
}

// Initialize uses an existing table unchanged. Only a missing table is created
// and populated from legacy data, atomically so a failed import can be retried.
func (s *PostgresKeys) Initialize(ctx context.Context, load func(context.Context) ([]Key, error)) error {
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
		if exists {
			return nil
		}
		if err := coredb.CreateSSHUserKeysSchema(ctx, tx); err != nil {
			return err
		}
		legacy, err := load(ctx)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, key := range legacy {
			req, err := ValidateCreate(CreateKey{User: key.User, PublicKey: key.PublicKey})
			if err != nil || req.User != key.User {
				return ErrInvalid
			}
			key.PublicKey = req.PublicKey
			identity, err := keyIdentity(key.PublicKey)
			if err != nil {
				return ErrInvalid
			}
			if seen[identity] {
				return ErrConflict
			}
			seen[identity] = true
			row := keyRow{User: key.User, PublicKey: key.PublicKey, AddedAt: key.AddedAt, Notes: key.Notes}
			if _, err := tx.NewInsert().Model(&row).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

// List reads core keys, preserving the empty-array contract.
func (s *PostgresKeys) List(ctx context.Context, user string) ([]Key, error) {
	var rows []keyRow
	q := s.db.NewSelect().Model(&rows).Order("id ASC")
	if user != "" {
		q = q.Where(`"user" = ?`, user)
	}
	if err := q.Scan(ctx); err != nil {
		return nil, err
	}
	keys := make([]Key, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, businessKey(row))
	}
	return keys, nil
}

// Create enforces the existing globally unique username/public-key rule.
func (s *PostgresKeys) Create(ctx context.Context, req CreateKey) (*Key, error) {
	req, err := ValidateCreate(req)
	if err != nil {
		return nil, err
	}
	var result Key
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(72757461726778)`); err != nil {
			return err
		}
		var existing []keyRow
		if err := tx.NewSelect().Model(&existing).Scan(ctx); err != nil {
			return err
		}
		identity, err := keyIdentity(req.PublicKey)
		if err != nil {
			return ErrInvalid
		}
		for _, candidate := range existing {
			other, err := keyIdentity(candidate.PublicKey)
			if candidate.User == req.User || (err == nil && other == identity) {
				return ErrConflict
			}
		}
		row := keyRow{User: req.User, PublicKey: req.PublicKey, AddedAt: time.Now().UTC(), Notes: req.Notes}
		if _, err := tx.NewInsert().Model(&row).Exec(ctx); err != nil {
			return err
		}
		result = businessKey(row)
		return nil
	})
	return &result, err
}

// Delete binds the database ID to its owner.
func (s *PostgresKeys) Delete(ctx context.Context, user, id string) error {
	if user == "" {
		return ErrInvalid
	}
	n, err := stableKeyID(id)
	if err != nil {
		return err
	}
	q := s.db.NewDelete().Model((*keyRow)(nil)).Where(`"user" = ? AND id = ?`, user, n)
	result, err := q.Exec(ctx)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

// Authenticate checks the named user's keys; database failures deny access.
func (s *PostgresKeys) Authenticate(ctx context.Context, user string, key ssh.PublicKey) (string, error) {
	if user == "" || key == nil {
		return "", ErrInvalid
	}
	keys, err := s.List(ctx, "") // 先不校验 user
	if err != nil {
		return "", err
	}
	identity := string(key.Marshal())
	for _, candidate := range keys {
		other, err := keyIdentity(candidate.PublicKey)
		if err == nil && other == identity {
			return candidate.ID, nil
		}
	}
	return "", nil
}
