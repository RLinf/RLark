package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestSSHKeyTenantRoutes(t *testing.T) {
	const route = "/api/v1/ssh-user-keys"
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	g := newMatrixGateway(t, stores)
	seedUser(stores, matrixSubjectA, matrixSubjectA, "user")
	seedUser(stores, matrixSubjectB, matrixSubjectB, "user")
	seedUser(stores, "admin", "admin", "admin")
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	principal := func(subject, role string) *gin.Engine {
		token, _, err := g.issueJWT(subject, subject, role)
		require.NoError(t, err)
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Request.Header.Set("Authorization", "Bearer "+token) })
		g.RegisterRoutes(r)
		return r
	}
	dual := principal(matrixSubjectB, "user")
	alice := principal(matrixSubjectA, "user")
	admin := principal("admin", "admin")
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	pk, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)
	input := createSSHUserKeyRequest{User: "worker", PublicKey: string(ssh.MarshalAuthorizedKey(pk))}
	call := func(r *gin.Engine, method, path, tenantID string, body any, status int) string {
		t.Helper()
		w := performJSONRequestWithTenant(t, r, method, route+path, body, tenantID)
		require.Equal(t, status, w.Code, w.Body.String())
		if method == http.MethodGet && status == http.StatusOK {
			require.Equal(t, tenantID, w.Header().Get(tenantHeader))
		}
		return w.Body.String()
	}
	call(admin, "GET", "", "", nil, 400)
	call(alice, "GET", "", testTenantB, nil, 404)
	var aliceKey sshUserKeyItem
	require.NoError(t, json.Unmarshal([]byte(call(alice, "POST", "", testTenantA, input, 200)), &aliceKey))
	require.Equal(t, "account:"+matrixSubjectA, aliceKey.LoginName)
	require.NotNil(t, aliceKey.Status)
	require.Equal(t, ssh.FingerprintSHA256(pk), aliceKey.Status.Fingerprint)
	call(alice, "POST", "", testTenantA, gin.H{"public_key": input.PublicKey, "name": "override", "accessPolicy": gin.H{"loginPodSelector": gin.H{}}}, 400)
	keyStore, err := g.keyManager()
	require.NoError(t, err)
	require.NoError(t, keyStore.(*security.SecretKeys).RecordAuthentication(t.Context(), testTenantA, aliceKey.ID, aliceKey.Status.Fingerprint, time.Now(), "192.0.2.4"))
	require.Contains(t, call(alice, "GET", "", testTenantA, nil, 200), "192.0.2.4")
	operator := call(admin, "GET", "", testTenantA, nil, 200)
	require.Contains(t, operator, aliceKey.Status.Fingerprint)
	require.NotContains(t, operator, "lastAuthenticated")
	require.JSONEq(t, "[]", call(dual, "GET", "/directory", testTenantA, nil, 200))
	call(admin, "GET", "/directory", testTenantA, nil, 403)
	directory := call(alice, "GET", "/directory", testTenantA, nil, 200)
	require.Contains(t, directory, aliceKey.ID)
	require.NotContains(t, directory, "lastAuthenticated")
	require.NotContains(t, directory, "192.0.2.4")
	call(dual, "DELETE", "/"+aliceKey.ID, testTenantA, nil, 404)
	call(dual, "PATCH", "/"+aliceKey.ID, testTenantA, gin.H{"name": "stolen"}, 404)
	call(alice, "PATCH", "/"+aliceKey.ID, testTenantA, gin.H{"name": "Laptop"}, 200)
	require.Contains(t, call(alice, "GET", "", testTenantA, nil, 200), "Laptop")
	require.JSONEq(t, "[]", call(dual, "GET", "", testTenantB, nil, 200))
	call(dual, "DELETE", "/0?user=worker", testTenantB, nil, 404)
	var created sshUserKeyItem
	require.NoError(t, json.Unmarshal([]byte(call(dual, "POST", "", testTenantB, input, 200)), &created))
	require.Equal(t, stores.users[matrixSubjectB].ID, created.OwnerID)
	call(dual, "POST", "", testTenantB, input, 409)
	call(dual, "DELETE", "/"+created.ID, testTenantB, nil, 200)
	var replacement sshUserKeyItem
	require.NoError(t, json.Unmarshal([]byte(call(dual, "POST", "", testTenantB, input, 200)), &replacement))
	require.NotEqual(t, created.ID, replacement.ID)
	call(dual, "DELETE", "/"+created.ID, testTenantB, nil, 404)
	call(dual, "DELETE", "/"+replacement.ID, testTenantB, nil, 200)
	// An empty personal list in tenant A does not release Alice's key material.
	require.JSONEq(t, "[]", call(dual, "GET", "", testTenantA, nil, 200))
	conflict := call(dual, "POST", "", testTenantA, input, 409)
	require.Contains(t, conflict, "ssh_public_key_registered")
	require.NotContains(t, conflict, aliceKey.ID)
	require.NotContains(t, conflict, aliceKey.OwnerID)
	call(alice, "DELETE", "/"+aliceKey.ID, testTenantA, nil, 200)
	require.JSONEq(t, "[]", call(alice, "GET", "/directory", testTenantA, nil, 200))
	store := stores.tenants[testTenantA]
	store.Status = tenant.StatusSuspended
	stores.tenants[testTenantA] = store
	call(dual, "DELETE", "/0?user=worker", testTenantA, nil, 403)
	name, err := security.SSHKeySecretName(testTenantB)
	require.NoError(t, err)
	secrets := g.rawClient.CoreV1().Secrets(g.managementNamespace())
	wrong, err := secrets.Get(t.Context(), name, metav1.GetOptions{})
	require.NoError(t, err)
	wrong.Labels[coretenant.IDLabel] = testTenantA
	_, err = secrets.Update(t.Context(), wrong, metav1.UpdateOptions{})
	require.NoError(t, err)
	call(dual, "GET", "", testTenantB, nil, 503)
	call(dual, "POST", "", testTenantB, input, 503)
	call(dual, "DELETE", "/0?user=worker", testTenantB, nil, 503)
}

func TestExternalSSHIdentityWithMixedManagerVersions(t *testing.T) {
	const owner = "u-external"
	ctx := t.Context()
	stores := newFakeTenancyStores()
	seedActiveTenant(stores, testTenantA)
	seedMembership(stores, owner, testTenantA, tenant.RoleMember)
	delete(stores.users, owner)
	g := newMatrixGateway(t, stores)
	dir := &testDirectory{record: &user{ID: owner, Role: "user", Username: "external"}}
	require.NoError(t, g.InitializeResources(Dependencies{
		KubeClient: g.kubeClient, RawClient: g.rawClient, Users: dir, UsersAuthoritative: true,
		JWTSigningKey: []byte("01234567890123456789012345678901"),
	}))
	token, _, err := g.issueJWT(owner, "external", "user")
	require.NoError(t, err)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Request.Header.Set("Authorization", "Bearer "+token) })
	g.RegisterRoutes(r)
	call := func(method, path string, body any, want int) string {
		t.Helper()
		w := performJSONRequestWithTenant(t, r, method, "/api/v1/ssh-user-keys"+path, body, testTenantA)
		require.Equal(t, want, w.Code, w.Body.String())
		return w.Body.String()
	}
	store, err := g.keyManager()
	require.NoError(t, err)
	future := testPersonalInput(t, owner, "future")
	future.ManagerConfig = json.RawMessage(`{"apiVersion":"future"}`)
	bad, err := store.Create(ctx, testTenantA, future)
	require.NoError(t, err)
	valid := testPersonalInput(t, owner, "valid")
	var added sshUserKeyItem
	require.NoError(t, json.Unmarshal([]byte(call("POST", "", createSSHUserKeyRequest{
		Name: "valid", PublicKey: valid.PublicKey,
	}, 200)), &added))
	for _, path := range []string{"", "/directory"} {
		var items []sshUserKeyItem
		require.NoError(t, json.Unmarshal([]byte(call("GET", path, nil, 200)), &items))
		require.Len(t, items, 1)
		require.Equal(t, added.ID, items[0].ID)
	}
	call("DELETE", "/"+bad.ID, nil, 409)
	saved, err := store.GetPublicKey(ctx, testTenantA, bad.ID)
	require.NoError(t, err)
	require.Equal(t, bad.Version, saved.Version)
	stores.memberships = nil
	g.InvalidateMemberships(owner)
	call("GET", "/directory", nil, 404)
}
