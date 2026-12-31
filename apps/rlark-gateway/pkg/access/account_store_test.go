package access

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountCredentialFailureRollsBackAndCanRetry(t *testing.T) {
	p := isolatedProvider(t)
	ctx := t.Context()
	caps := CapabilitiesOf(NewUserSystemProvider(p))
	exec := func(sql string) {
		t.Helper()
		_, err := p.db.ExecContext(ctx, sql)
		require.NoError(t, err)
	}
	const password = "Example123!"
	// Fail the second insert, after the directory row was written.
	exec("ALTER TABLE user_credentials ADD CONSTRAINT reject_insert CHECK (false)")
	_, err := caps.Administration.CreateUser(ctx, "alice", "", password)
	require.Error(t, err)
	users, err := p.List(ctx)
	require.NoError(t, err)
	require.Empty(t, users)
	exec("ALTER TABLE user_credentials DROP CONSTRAINT reject_insert")
	user, err := caps.Administration.CreateUser(ctx, "alice", "", password)
	require.NoError(t, err)
	// An independent reference blocks credential removal after the status update.
	exec("CREATE TABLE held_credentials (subject_id VARCHAR REFERENCES user_credentials(subject_id))")
	exec("INSERT INTO held_credentials SELECT subject_id FROM user_credentials")
	require.Error(t, caps.Administration.DeleteUser(ctx, "alice"))
	login, err := p.Authenticate(ctx, "alice", password)
	require.NoError(t, err)
	require.Equal(t, user.ID, login.ID)
	exec("DROP TABLE held_credentials")
	require.NoError(t, caps.Administration.DeleteUser(ctx, "alice"))
	_, err = p.Authenticate(ctx, "alice", password)
	require.ErrorIs(t, err, ErrInvalidCredentials)
}

func TestTenantProviderDoesNotFallbackToStandalone(t *testing.T) {
	dir := isolatedProvider(t)
	ctx := t.Context()
	account, err := dir.CreateUser(ctx, "alice", "", "Example123!")
	require.NoError(t, err)
	p := NewTenantDatabaseUserSystemProvider(dir.db)
	_, err = p.Get(ctx, account.ID)
	require.Error(t, err)
	_, err = p.List(ctx)
	require.Error(t, err)
	_, _, err = p.AuthenticateInTenant(ctx, "alice", "default", "Example123!")
	require.Error(t, err)
	require.Error(t, p.DeleteUser(ctx, account.Username))
	_, err = dir.Authenticate(ctx, "alice", "Example123!")
	require.NoError(t, err)
}

type collidingAccountStore struct {
	accountStore
	attempts   []string
	collisions int
}

func (s *collidingAccountStore) insertAccount(ctx context.Context, account User, hash string) (bool, error) {
	s.attempts = append(s.attempts, account.ID)
	if len(s.attempts) <= s.collisions {
		account.ID = "u-existing"
	}
	return s.accountStore.insertAccount(ctx, account, hash)
}

func TestAccountIDCollisionRetriesOnlyPrimaryKey(t *testing.T) {
	p := isolatedProvider(t)
	ctx := t.Context()
	insertAccount(t, p, "u-existing", "existing", "user", UserStatusActive, "")
	store := &collidingAccountStore{accountStore: p.store, collisions: 1}
	service := accountService{store: store}
	password, err := GenerateTemporaryPassword()
	require.NoError(t, err)
	created, err := service.CreateUser(ctx, "alice", "", password)
	require.NoError(t, err)
	require.Len(t, store.attempts, 2)
	require.NotEqual(t, store.attempts[0], store.attempts[1])
	require.Equal(t, store.attempts[1], created.ID)
	loggedIn, err := p.Authenticate(ctx, "alice", password)
	require.NoError(t, err)
	require.Equal(t, created.ID, loggedIn.ID)

	store.attempts = nil
	store.collisions = 10
	_, err = service.CreateUser(ctx, "alice", "", password)
	require.ErrorIs(t, err, ErrUserAlreadyExists)
	require.Len(t, store.attempts, 1)
	store.attempts = nil
	_, err = service.CreateUser(ctx, "bob", "", password)
	require.ErrorIs(t, err, errUserIDCollision)
	require.Len(t, store.attempts, 3)
	var count int
	require.NoError(t, p.db.QueryRowContext(ctx, "SELECT count(*) FROM user_credentials").Scan(&count))
	require.Equal(t, 1, count)
}
