package appdata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/directoryschema"
	"github.com/uptrace/bun/driver/pgdriver"
)

// ErrConflict means another request updated the application settings.
var ErrConflict = errors.New("application settings changed")

// LegacyData is the validated startup import. It contains no signing private key.
type LegacyData struct {
	Settings       json.RawMessage
	PasswordHashes map[string]string
}

// Store owns only Gateway tables. Construction does not initialize data.
type Store struct{ db *sql.DB }

// Open creates and checks a context-aware PostgreSQL connection.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(cfg.dsn())))
	db.SetMaxOpenConns(cfg.MaxOpenConns)
	db.SetMaxIdleConns(cfg.MaxIdleConns)
	db.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	db.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("connect application database: %w", err), db.Close())
	}
	return &Store{db: db}, nil
}

// Close releases the application connection pool.
func (s *Store) Close() error { return s.db.Close() }

// DB returns the connection pool so another package that owns a separate
// schema in the same database can share it instead of opening a second pool.
// Callers must not query or mutate Gateway tables through it; only this
// package owns them.
func (s *Store) DB() *sql.DB { return s.db }

// Initialize serializes schema creation and the one-time legacy import in one
// transaction. Failed imports leave no partial data. The loader is not called
// when the settings table exists, even if it is empty.
func (s *Store) Initialize(ctx context.Context, load func(context.Context) (LegacyData, error)) (initErr error) {
	if load == nil {
		return fmt.Errorf("application initialization requires a loader")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin application initialization: %w", err)
	}
	defer func() {
		// Commit or cancellation may have already completed the transaction.
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			initErr = errors.Join(initErr, fmt.Errorf("rollback application initialization: %w", err))
		}
	}()
	// A fixed application-specific lock serializes startup across replicas.
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(72757461726777)`); err != nil {
		return fmt.Errorf("lock application initialization: %w", err)
	}
	var settingsExist, usersExist bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('rlark_gateway_settings') IS NOT NULL, to_regclass('users') IS NOT NULL`).Scan(&settingsExist, &usersExist); err != nil {
		return err
	}
	// The identity tables are created independently of the settings table so a
	// deployment that was initialized before the database user system existed
	// still gains them on its next start. Existing rows are never rewritten.
	if !usersExist {
		if err := directoryschema.CreateStandalone(ctx, tx); err != nil {
			return err
		}
		if settingsExist {
			hashes, err := storedPasswordHashes(ctx, tx)
			if err != nil {
				return err
			}
			if err := directoryschema.Seed(ctx, tx, hashes); err != nil {
				return err
			}
		}
	}
	if settingsExist {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE rlark_gateway_settings (key text PRIMARY KEY, value jsonb NOT NULL, revision bigint NOT NULL DEFAULT 1)`); err != nil {
		return fmt.Errorf("create application schema: %w", err)
	}
	legacy, err := load(ctx)
	if err != nil {
		return fmt.Errorf("load legacy application data: %w", err)
	}
	values, err := flattenSettings(legacy.Settings)
	if err != nil {
		return err
	}
	credentials, err := access.FixedCredentials(legacy.PasswordHashes)
	if err != nil {
		return err
	}
	for _, credential := range credentials {
		raw, err := json.Marshal(credential.PasswordHash)
		if err != nil {
			return err
		}
		values[passwordKey(credential.Username)] = raw
	}
	for key, value := range values {
		if _, err := tx.ExecContext(ctx, `INSERT INTO rlark_gateway_settings(key,value) VALUES($1,$2::jsonb)`, key, string(value)); err != nil {
			return fmt.Errorf("import application setting: %w", err)
		}
	}
	if err := directoryschema.Seed(ctx, tx, legacy.PasswordHashes); err != nil {
		return err
	}
	return tx.Commit()
}

// VerifyInitialized checks settings and fixed-account credentials without DDL or import.
func (s *Store) VerifyInitialized(ctx context.Context) error {
	if _, _, err := s.LoadSettings(ctx); err != nil {
		return err
	}
	_, err := s.ListCredentials(ctx)
	return err
}

// HealthCheck verifies database connectivity without changing application data.
func (s *Store) HealthCheck(ctx context.Context) error { return s.db.PingContext(ctx) }

// LoadSettings reads the current settings and concurrency revision.
func (s *Store) LoadSettings(ctx context.Context) (json.RawMessage, int64, error) {
	return loadSettings(ctx, s.db)
}

// SaveSettings uses compare-and-swap so concurrent category edits cannot be lost.
func (s *Store) SaveSettings(ctx context.Context, data json.RawMessage, revision int64) error {
	values, err := flattenSettings(data)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(72757461726777)`); err != nil {
		return err
	}
	current, token, err := loadSettings(ctx, tx)
	if err != nil {
		return err
	}
	if token != revision {
		return ErrConflict
	}
	old, err := flattenSettings(current)
	if err != nil {
		return err
	}
	for key := range old {
		if _, exists := values[key]; !exists {
			if _, err := tx.ExecContext(ctx, `DELETE FROM rlark_gateway_settings WHERE key=$1`, key); err != nil {
				return err
			}
		}
	}
	for key, value := range values {
		if _, err := tx.ExecContext(ctx, `INSERT INTO rlark_gateway_settings(key,value) VALUES($1,$2::jsonb) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,revision=rlark_gateway_settings.revision+1 WHERE rlark_gateway_settings.value IS DISTINCT FROM EXCLUDED.value`, key, string(value)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListCredentials supplies database-backed identities to the default login module.
func (s *Store) ListCredentials(ctx context.Context) ([]access.Credential, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key,value FROM rlark_gateway_settings WHERE key IN ('auth.admin.passwordHash','auth.user.passwordHash')`)
	if err != nil {
		return nil, err
	}
	hashes, err := readPasswordHashes(rows)
	if err != nil {
		return nil, err
	}
	return access.FixedCredentials(hashes)
}

func passwordKey(username string) string { return "auth." + username + ".passwordHash" }

func readPasswordHashes(rows *sql.Rows) (hashes map[string]string, result error) {
	defer func() { result = errors.Join(result, rows.Close()) }()
	hashes = map[string]string{}
	for rows.Next() {
		var key string
		var raw []byte
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		var hash string
		if err := json.Unmarshal(raw, &hash); err != nil {
			return nil, fmt.Errorf("invalid fixed-account password setting")
		}
		for _, username := range []string{"admin", "user"} {
			if key == passwordKey(username) {
				hashes[username] = hash
			}
		}
	}
	return hashes, rows.Err()
}

type settingsReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// loadSettings reconstructs the HTTP view without exposing reserved auth settings.
// The revision is an opaque snapshot token, not a single persisted config revision.
func loadSettings(ctx context.Context, db settingsReader) (data json.RawMessage, token int64, result error) {
	rows, err := db.QueryContext(ctx, `SELECT key,value,revision FROM rlark_gateway_settings WHERE key NOT LIKE 'auth.%' AND key <> 'auth' ORDER BY key`)
	if err != nil {
		return nil, 0, err
	}
	defer func() { result = errors.Join(result, rows.Close()) }()
	root := map[string]any{}
	hash := sha256.New()
	for rows.Next() {
		var key string
		var raw []byte
		var revision int64
		if err := rows.Scan(&key, &raw, &revision); err != nil {
			return nil, 0, err
		}
		encoded, _ := json.Marshal([]any{key, string(raw), revision})
		_, _ = hash.Write(encoded)
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			return nil, 0, err
		}
		parts := strings.Split(key, ".")
		object := root
		for i, part := range parts {
			if part == "" {
				return nil, 0, fmt.Errorf("invalid application setting key")
			}
			if i == len(parts)-1 {
				if _, exists := object[part]; exists {
					return nil, 0, fmt.Errorf("conflicting application setting keys")
				}
				object[part] = value
				break
			}
			next, exists := object[part]
			if !exists {
				child := map[string]any{}
				object[part] = child
				object = child
				continue
			}
			child, ok := next.(map[string]any)
			if !ok {
				return nil, 0, fmt.Errorf("conflicting application setting keys")
			}
			object = child
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	data, err = json.Marshal(root)
	return data, int64(binary.BigEndian.Uint64(hash.Sum(nil)[:8]) & ((1 << 63) - 1)), err
}

func flattenSettings(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return nil, fmt.Errorf("application settings must be a JSON object")
	}
	values := map[string]json.RawMessage{}
	var visit func(string, map[string]json.RawMessage) error
	visit = func(prefix string, object map[string]json.RawMessage) error {
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if key == "" || strings.Contains(key, ".") || (prefix == "" && key == "auth") {
				return fmt.Errorf("invalid or reserved application setting key")
			}
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			var child map[string]json.RawMessage
			value := bytes.TrimSpace(object[key])
			if len(value) > 0 && value[0] == '{' {
				if err := json.Unmarshal(value, &child); err != nil {
					return err
				}
				if len(child) > 0 {
					if err := visit(path, child); err != nil {
						return err
					}
					continue
				}
			}
			values[path] = value
		}
		return nil
	}
	return values, visit("", root)
}

// storedPasswordHashes reads the fixed-account hashes from the settings table.
// It is used when the settings table already exists but the identity tables do
// not, which is the upgrade path from a deployment that predates the database
// user system.
func storedPasswordHashes(ctx context.Context, tx *sql.Tx) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT key,value FROM rlark_gateway_settings WHERE key IN ('auth.admin.passwordHash','auth.user.passwordHash')`)
	if err != nil {
		return nil, fmt.Errorf("read fixed-account credentials: %w", err)
	}
	hashes, err := readPasswordHashes(rows)
	if err != nil {
		return nil, err
	}
	return hashes, nil
}
