package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	rlarkfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/access"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

type testDirectory struct {
	record  *access.User
	err     error
	lookups []string
}

func (d *testDirectory) ResolveIdentity(_ context.Context, c access.AuthCredential) (*access.User, error) {
	if c.Type != access.CredentialTypePassword || c.Username != "alice" || c.Password != "example" {
		return nil, access.ErrInvalidCredentials
	}
	return d.record, d.err
}

func (d *testDirectory) GetUser(_ context.Context, id string) (*access.User, error) {
	d.lookups = append(d.lookups, id)
	return d.record, d.err
}

func (d *testDirectory) ListUsers(context.Context) ([]access.User, error) {
	return nil, d.err
}

func TestAuthoritativeDirectoryAdmission(t *testing.T) {
	const (
		subject = "u-external"
		member  = "te-aaaaaaaaaaaaaaaa"
		other   = "te-bbbbbbbbbbbbbbbb"
		jobs    = "/api/v1/rlinf.io/v1alpha1/jobs"
		me      = "/api/v1/users/me"
	)
	store := newFakeTenancyStores()
	seedTenant(store, member, tenant.StatusActive, time.Now())
	seedTenant(store, other, tenant.StatusActive, time.Now())
	seedMembership(store, subject, member, tenant.RoleMember)
	delete(store.users, subject) // The directory owns this subject, the store owns its membership.
	g := newTenancyGateway(store)
	account := access.User{ID: subject, Username: "alice", Role: "user", TenantIDs: []string{other}}
	dir := &testDirectory{record: &account}
	require.NoError(t, g.InitializeResources(Dependencies{
		KubeClient: rlarkfake.NewSimpleClientset(), JWTSigningKey: []byte("01234567890123456789012345678901"),
		Users: dir, UsersAuthoritative: true,
	}))
	r := gin.New()
	g.RegisterRoutes(r)
	login := func(want int) string {
		t.Helper()
		w := doJSONWithHeaders(t, r, http.MethodPost, "/api/v1/auth/login", loginRequest{Username: "alice", Password: "example"}, nil)
		require.Equal(t, want, w.Code)
		var body struct{ Token string }
		decodeBody(t, w, &body)
		return body.Token
	}
	token := login(http.StatusOK)
	require.NotEmpty(t, token)
	get := func(path, tenantID string, want int) string {
		t.Helper()
		dir.lookups = nil
		w := doJSONWithHeaders(t, r, http.MethodGet, path, nil, map[string]string{"Authorization": "Bearer " + token, tenantHeader: tenantID})
		require.Equal(t, want, w.Code, w.Body.String())
		require.Equal(t, []string{subject}, dir.lookups)
		return w.Body.String()
	}
	account.Username = "renamed"
	profile := get(me, "", http.StatusOK)
	require.Contains(t, profile, "renamed")
	require.Contains(t, profile, member)
	require.NotContains(t, profile, other)
	get(jobs, member, http.StatusOK)
	get(jobs, other, http.StatusNotFound)
	require.NoError(t, g.checkTerminalAccess(t.Context(), subject, member))

	// Even a matching active local row cannot override the directory.
	store.users[subject] = tenant.User{ID: subject, Username: "alice", Status: tenant.UserStatusActive, PlatformRole: "user"}
	account.Disabled = true
	require.Empty(t, login(http.StatusUnauthorized))
	get(jobs, member, http.StatusUnauthorized)
	require.Error(t, g.checkTerminalAccess(t.Context(), subject, member))
	account.Disabled = false
	account.Role = roleAdmin
	get(me, "", http.StatusUnauthorized)
	account.Role = "user"
	account.ID = "u-different"
	get(me, "", http.StatusUnauthorized)
	account.ID = subject
	dir.record = nil
	get(me, "", http.StatusUnauthorized)
	dir.err = fmt.Errorf("inactive: %w", access.ErrInvalidCredentials)
	get(me, "", http.StatusUnauthorized)
	dir.err = fmt.Errorf("removed: %w", access.ErrUserNotFound)
	get(me, "", http.StatusUnauthorized)
	dir.err = errors.New("private directory error")
	require.NotContains(t, get(jobs, member, http.StatusServiceUnavailable), "private directory error")
	dir.err, dir.record = nil, &account
	get(jobs, member, http.StatusOK)
	require.NoError(t, g.checkTerminalAccess(t.Context(), subject, member))
	store.memberships = nil
	g.InvalidateMemberships(subject)
	get(jobs, member, http.StatusNotFound)
	require.Error(t, g.checkTerminalAccess(t.Context(), subject, member))
}

func TestAuthoritativeDirectoryWiring(t *testing.T) {
	g := NewGateway(Config{})
	require.Error(t, g.InitializeResources(Dependencies{UsersAuthoritative: true}))
	dir := &testDirectory{}
	deps := Dependencies{Users: dir, UsersAuthoritative: true, KubeClient: rlarkfake.NewSimpleClientset(), JWTSigningKey: []byte("01234567890123456789012345678901")}
	require.NoError(t, g.InitializeResources(deps))
	g.SetTenancy(newFakeTenancyStores())
	require.Same(t, dir, g.userProvider())
	legacy, _, err := g.issueJWT("root", "", roleAdmin)
	require.NoError(t, err)
	r := gin.New()
	g.RegisterRoutes(r)
	w := doJSONWithHeaders(t, r, http.MethodGet, "/api/v1/users/me", nil, map[string]string{"Authorization": "Bearer " + legacy})
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Empty(t, dir.lookups)
	deps.UsersAuthoritative = false
	require.NoError(t, g.InitializeResources(deps))
	w = doJSONWithHeaders(t, r, http.MethodGet, "/api/v1/users/me", nil, map[string]string{"Authorization": "Bearer " + legacy})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Empty(t, dir.lookups)
}
