package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"testing"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSSHPolicyRecomputesAccessAndPreservesUnknownVersions(t *testing.T) {
	ctx := t.Context()
	u := &user{ID: "u-user", Username: "user", Role: "user", TenantIDs: []string{"default"}}
	g := NewGateway(DefaultConfig())
	g.users = stubUserProvider{caller: u}
	g.rawClient = fake.NewSimpleClientset()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	public, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)
	input, err := personalInput(u.ID, createSSHUserKeyRequest{Name: "laptop", PublicKey: string(ssh.MarshalAuthorizedKey(public))})
	require.NoError(t, err)
	store, err := g.keyManager()
	require.NoError(t, err)
	k, err := store.Create(ctx, "default", input)
	require.NoError(t, err)
	read := func() *security.Key {
		current, err := store.GetPublicKey(ctx, "default", k.ID)
		require.NoError(t, err)
		return current
	}
	for _, disabled := range []bool{true, false} {
		u.Disabled = disabled
		require.NoError(t, g.syncSSHPolicies(ctx))
		current := read()
		require.Equal(t, !disabled, current.AccessPolicy.Allows(true, labels.Set{security.AuthorizedKeyLabel: "true"}))
		require.False(t, current.AccessPolicy.Allows(false, nil))
		require.False(t, current.AccessPolicy.Allows(true, nil))
		require.NoError(t, g.syncSSHPolicies(ctx))
		require.Equal(t, current.Version, read().Version)
	}
	u.TenantIDs = nil
	require.NoError(t, g.syncSSHPolicies(ctx))
	current := read()
	require.Nil(t, current.AccessPolicy.LoginPodSelector)
	req := current.Input()
	req.ManagerConfig = json.RawMessage(`{"apiVersion":"future","opaque":true}`)
	require.NoError(t, store.Update(ctx, "default", current.ID, current.Version, req))
	require.ErrorIs(t, g.syncSSHPolicies(ctx), security.ErrConflict)
	require.JSONEq(t, string(req.ManagerConfig), string(read().ManagerConfig))
}

func testPersonalInput(t *testing.T, owner, name string) security.CreateKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	public, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)
	input, err := personalInput(owner, createSSHUserKeyRequest{Name: name, PublicKey: string(ssh.MarshalAuthorizedKey(public))})
	require.NoError(t, err)
	return input
}

func TestSSHPolicyMembershipPerTenantAndPass(t *testing.T) {
	const owner = "u-external"
	ctx := t.Context()
	stores := newFakeTenancyStores()
	seedActiveTenant(stores, testTenantA)
	seedActiveTenant(stores, testTenantB)
	seedMembership(stores, owner, testTenantA, tenant.RoleMember)
	delete(stores.users, owner)
	dir := &testDirectory{record: &user{ID: owner, Username: "external", Role: "user", TenantIDs: []string{testTenantB}}}
	g := newMatrixGateway(t, stores)
	g.users, g.externalSSHUserDirectory = dir, true
	store, err := g.keyManager()
	require.NoError(t, err)
	var keys []*security.Key
	for _, scope := range []string{testTenantA, testTenantB} {
		for _, name := range []string{"desktop", "laptop"} {
			key, err := store.Create(ctx, scope, testPersonalInput(t, owner, name))
			require.NoError(t, err)
			keys = append(keys, key)
		}
	}
	check := func(activeTenant string, outage bool) {
		t.Helper()
		stores.lists, dir.lookups = 0, nil
		err := g.syncSSHPolicies(ctx)
		if outage {
			require.ErrorIs(t, err, errFakeOutage)
		} else {
			require.NoError(t, err)
			require.Equal(t, 2, stores.lists)
		}
		require.Len(t, dir.lookups, 2)
		for _, key := range keys {
			current, err := store.GetPublicKey(ctx, key.TenantID, key.ID)
			require.NoError(t, err)
			require.Equal(t, key.TenantID == activeTenant, current.AccessPolicy.LoginPodSelector != nil)
		}
	}
	check(testTenantA, false)
	stores.memberships[0].TenantID = testTenantB
	check(testTenantB, false)
	dir.err = errFakeOutage
	check("", true)
	dir.err = nil
	check(testTenantB, false)
}
