package gateway

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenantstore"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	metafake "k8s.io/client-go/metadata/fake"
)

// Exercise provider and tenant writes against the complete Gateway schema.
func TestDatabaseDirectoryLifecycle(t *testing.T) {
	config := applicationTestConfig(t)
	config.UseDatabaseUserSystem = true
	ctx := t.Context()
	g := NewGateway(config)
	users, err := g.initializeApplicationData(ctx, fake.NewSimpleClientset(), metafake.NewSimpleMetadataClient(runtime.NewScheme()), "test")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, g.applicationDB.Close()) })
	db := g.applicationDB.DB()
	store := tenantstore.NewTenancyStore(bun.NewDB(db, pgdialect.New()))
	provider, ok := users.(*access.DatabaseUserSystemProvider)
	require.True(t, ok)
	password, err := access.GenerateTemporaryPassword()
	require.NoError(t, err)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, e := provider.CreateUser(ctx, "alice", "", password)
			results <- e
		}()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, access.ErrUserAlreadyExists)
	owner, err := provider.Authenticate(ctx, "alice", password)
	require.NoError(t, err)
	require.Equal(t, []string{}, owner.TenantIDs)
	const workspace = "default"
	founder, _, err := store.TransferOwner(ctx, workspace, owner.ID, access.ReservedAdminUserID)
	require.NoError(t, err)
	require.ErrorIs(t, provider.DeleteUser(ctx, owner.Username), access.ErrActiveMembership)
	_, err = provider.Authenticate(ctx, owner.Username, password)
	require.NoError(t, err)
	require.Error(t, store.DeleteMembership(ctx, workspace, founder.ID, owner.ID))
	other, err := provider.CreateUser(ctx, "other", "", password)
	require.NoError(t, err)
	require.Equal(t, []string{}, other.TenantIDs)
	profile, err := provider.Get(ctx, other.ID)
	require.NoError(t, err)
	require.Equal(t, []string{}, profile.TenantIDs)

	t.Run("concurrent lists with one connection", func(t *testing.T) {
		db.SetMaxOpenConns(1)
		defer db.SetMaxOpenConns(0)
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		type result struct {
			users []access.User
			err   error
		}
		lists := make(chan result, 6)
		for range cap(lists) {
			go func() { users, err := provider.List(bounded); lists <- result{users, err} }()
		}
		for range cap(lists) {
			r := <-lists
			require.NoError(t, r.err)
			require.Len(t, r.users, 4)
			for _, want := range []struct {
				id      string
				tenants []string
			}{{owner.ID, []string{workspace}}, {other.ID, []string{}}} {
				idx := slices.IndexFunc(r.users, func(u access.User) bool { return u.ID == want.id })
				require.NotEqual(t, -1, idx)
				require.Equal(t, want.tenants, r.users[idx].TenantIDs)
			}
		}
	})
	require.NoError(t, store.RenameAccount(ctx, owner.ID, workspace, "lead"))
	profile, err = provider.Get(ctx, owner.ID)
	require.NoError(t, err)
	require.NotNil(t, profile.UsernameChangedAt)
	require.Error(t, store.RenameAccount(ctx, owner.ID, "", "another"))
	peer, _, err := store.TransferOwner(ctx, workspace, other.ID, owner.ID)
	require.NoError(t, err)
	require.ErrorIs(t, provider.DeleteUser(ctx, other.Username), access.ErrActiveMembership)
	_, _, err = store.TransferOwner(ctx, workspace, owner.ID, other.ID)
	require.NoError(t, err)
	require.ErrorIs(t, provider.DeleteUser(ctx, other.Username), access.ErrActiveMembership)
	require.NoError(t, store.DeleteMembership(ctx, workspace, peer.ID, owner.ID))
	events, err := store.ListTenantEvents(ctx, workspace, 20)
	require.NoError(t, err)
	require.NotEmpty(t, events)
	require.Equal(t, "MemberRemoved", events[0].Type)
	require.NoError(t, provider.DeleteUser(ctx, other.Username))
	require.Error(t, store.SetCredential(ctx, other.ID, "unusable", true))
	var remaining int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM user_credentials WHERE subject_id=$1", other.ID).Scan(&remaining))
	require.Zero(t, remaining)
	_, _, err = store.TransferOwner(ctx, workspace, other.ID, owner.ID)
	require.Error(t, err)
	_, err = provider.Authenticate(ctx, other.Username, password)
	require.ErrorIs(t, err, access.ErrInvalidCredentials)

	// Either ordering is valid. Both operations cannot commit for the same subject.
	racing, err := provider.CreateUser(ctx, "racing", "", password)
	require.NoError(t, err)

	go func() { results <- provider.DeleteUser(ctx, racing.Username) }()
	_, _, addErr := store.TransferOwner(ctx, workspace, racing.ID, owner.ID)
	deleteErr := <-results
	if addErr == nil {
		require.ErrorIs(t, deleteErr, access.ErrActiveMembership)
	} else {
		require.NoError(t, deleteErr)
	}
	var invalid int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM users u JOIN tenant_memberships m ON m.subject_id=u.id WHERE u.status='Deleted' AND m.status='Active'`).Scan(&invalid))
	require.Zero(t, invalid)
}
