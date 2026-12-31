package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/uptrace/bun/driver/pgdriver"
)

type sqlAccountStore struct {
	db          *sql.DB
	withTenancy bool
}

// insertAccount writes the identity and its credential in the same transaction.
func (p sqlAccountStore) insertAccount(ctx context.Context, account User, hash string) (bool, error) {
	id, username := account.ID, account.Username
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("create user: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 1569))`, username); err != nil {
		return false, fmt.Errorf("lock username: %w", err)
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE username = $1)`, username).Scan(&exists); err != nil {
		return false, fmt.Errorf("check username: %w", err)
	}
	if exists {
		return false, ErrUserAlreadyExists
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO users(id,username,display_name,platform_role,status,created_at,updated_at)
VALUES($1,$2,$3,$4,$5,now(),now())`, id, username, account.DisplayName, account.Role, UserStatusActive); err != nil {
		var pgErr pgdriver.Error
		if errors.As(err, &pgErr) && pgErr.Field('C') == "23505" {
			switch pgErr.Field('n') {
			case "users_pkey":
				return false, errUserIDCollision
			case "idx_users_directory_username":
				return false, ErrUserAlreadyExists
			}
		}
		return false, fmt.Errorf("create user: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_credentials(subject_id,password_hash,must_change_password,updated_at)
VALUES($1,$2,false,now())`, id, hash); err != nil {
		return false, fmt.Errorf("create user credential: %w", err)
	}
	standalone, err := standaloneDirectory(ctx, tx, p.withTenancy)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("create user: %w", err)
	}

	return standalone, nil
}

func (p sqlAccountStore) deleteUnboundAccount(ctx context.Context, username string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var id string
	var matches int
	standalone, err := standaloneDirectory(ctx, tx, p.withTenancy)
	if err != nil {
		return err
	}
	// The directory name selects the deletion target. An active membership
	// alias can make that short name ambiguous, but cannot select a target.
	nameMatch := "u.username = $1"
	if !standalone {
		nameMatch += ` OR EXISTS (SELECT 1 FROM tenant_memberships m WHERE m.subject_id = u.id
		    AND m.status = $2 AND to_jsonb(m)->>'subject_type' = 'User' AND to_jsonb(m)->>'username' = $1)`
	}
	err = tx.QueryRowContext(ctx, `SELECT count(*), COALESCE(min(id) FILTER (WHERE directory_match),'') FROM (
		SELECT u.id, u.username = $1 AS directory_match FROM users u WHERE u.status = $2 AND (`+nameMatch+`) ORDER BY u.id LIMIT 2 FOR UPDATE OF u
	) candidates`, username, UserStatusActive).Scan(&matches, &id)
	if err != nil {
		return fmt.Errorf("find user to delete: %w", err)
	}
	if matches > 1 {
		return ErrAmbiguousUsername
	}
	if id == "" {
		return ErrUserNotFound
	}
	if id == ReservedAdminUserID || id == ReservedUserUserID {
		return ErrReservedUser
	}
	// Membership insertion takes the same user row lock. Check in a new
	// statement so we also see inserts that committed while acquiring it.
	// Role transfers, member removal and their events stay with tenantstore.
	if !standalone {
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tenant_memberships
			WHERE subject_id=$1 AND subject_type='User' AND status=$2)`, id, UserStatusActive).Scan(&active); err != nil {
			return fmt.Errorf("check active memberships: %w", err)
		}
		if active {
			return ErrActiveMembership
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET status = 'Deleted', updated_at = now() WHERE id = $1`, id); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_credentials WHERE subject_id = $1`, id); err != nil {
		return fmt.Errorf("delete user credential: %w", err)
	}
	return tx.Commit()
}

func (p sqlAccountStore) activePasswordHash(ctx context.Context, subjectID string) (string, error) {
	var oldHash string
	err := p.db.QueryRowContext(ctx, `SELECT c.password_hash FROM users u JOIN user_credentials c ON c.subject_id=u.id WHERE u.id=$1 AND u.status=$2`, subjectID, UserStatusActive).Scan(&oldHash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvalidCredentials
	}
	if err != nil {
		return "", fmt.Errorf("read account credential: %w", err)
	}

	return oldHash, nil
}

func (p sqlAccountStore) replacePassword(ctx context.Context, subjectID, oldHash, hash string) error {
	res, err := p.db.ExecContext(ctx, `UPDATE user_credentials SET password_hash=$1,must_change_password=false,updated_at=now() WHERE subject_id=$2 AND password_hash=$3`, hash, subjectID, oldHash)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrInvalidCredentials
	}
	return nil
}
