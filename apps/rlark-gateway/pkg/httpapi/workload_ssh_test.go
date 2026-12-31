package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestWorkloadSSHDirectoryAdmission(t *testing.T) {
	const owner = "u-test"
	stores := newFakeTenancyStores()
	seedActiveTenant(stores, testTenantA)
	stores.users["test"] = tenant.User{ID: owner, Username: "test", Status: tenant.UserStatusActive}
	seedMembership(stores, owner, testTenantA, tenant.RoleMember)
	stores.memberships[0].SubjectType = tenant.SubjectTypeUser
	g := newMatrixGateway(t, stores)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	key, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)
	line := string(ssh.MarshalAuthorizedKey(key))
	input, err := personalInput(owner, createSSHUserKeyRequest{Name: "laptop", PublicKey: line})
	require.NoError(t, err)
	store := security.NewSecretKeys(g.rawClient.CoreV1().Secrets(g.managementNamespace()))
	registration, err := store.Create(t.Context(), testTenantA, input)
	require.NoError(t, err)
	job := func(task string) json.RawMessage {
		bytes, err := json.Marshal(gin.H{"spec": gin.H{"tasks": []any{gin.H{"name": task, "environments": []any{gin.H{"type": "rlinf.io/ssh", "version": "v1", "parameters": gin.H{"authorizedKeys": []string{line}}}}}}}})
		require.NoError(t, err)
		return bytes
	}
	future := testPersonalInput(t, owner, "future")
	future.ManagerConfig = json.RawMessage(`{"apiVersion":"future"}`)
	_, err = store.Create(t.Context(), testTenantA, future)
	require.NoError(t, err)
	subject := owner
	allow := func(tenantID string, body json.RawMessage, previous any, patch bool) bool {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/jobs", nil)
		c.Set(authRoleKey, "user")
		c.Set(authSubjectKey, subject)
		return g.validateWorkloadSSH(c, "jobs", tenantID, body, previous, patch)
	}
	require.True(t, allow(testTenantA, job("actor"), nil, false))
	unsupported, err := json.Marshal(gin.H{"spec": gin.H{"sshPublicKey": future.PublicKey}})
	require.NoError(t, err)
	require.False(t, allow(testTenantA, unsupported, nil, false), "incompatible registration must not authorize a new Job")
	require.False(t, allow(testTenantB, job("actor"), nil, false))
	seedUser(stores, "u-other", "u-other", "user")
	seedMembership(stores, "u-other", testTenantA, tenant.RoleMember)
	subject = "u-other"
	require.False(t, allow(testTenantA, job("actor"), nil, false), "another active member's key")
	clone, err := json.Marshal(gin.H{"spec": gin.H{"sshPublicKey": line}})
	require.NoError(t, err)
	require.False(t, allow(testTenantA, clone, nil, false))
	subject = owner
	require.True(t, allow(testTenantA, clone, nil, false))
	stores.memberships = nil
	require.False(t, allow(testTenantA, job("actor"), nil, false), "inactive owner")
	require.True(t, allow(testTenantA, job("actor"), job("actor"), false), "existing snapshot")
	require.False(t, allow(testTenantA, job("worker"), job("actor"), true), "unregistered key added to another role")
	seedMembership(stores, owner, testTenantA, tenant.RoleMember)
	stores.memberships[0].SubjectType = tenant.SubjectTypeUser
	require.True(t, allow(testTenantA, clone, nil, false))
	require.NoError(t, store.DeletePublicKey(t.Context(), testTenantA, registration.ID, registration.Version))
	require.False(t, allow(testTenantA, clone, nil, false), "deleted while the form was open")
	require.True(t, allow(testTenantA, clone, json.RawMessage(clone), false), "preserve unchanged snapshot")
}
