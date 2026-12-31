package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"k8s.io/client-go/kubernetes/fake"
)

type scopedKeyRecorder struct {
	fakeSecurityKeys
	tenantID string
}

func (s *scopedKeyRecorder) ListPublicKeys(_ context.Context, tenantID, subject string, limit, offset int) (*security.PublicKeyPage, error) {
	s.tenantID = tenantID
	return &security.PublicKeyPage{Items: []security.Key{}, Limit: limit, Offset: offset}, nil
}
func (s *scopedKeyRecorder) GetPublicKey(_ context.Context, tenantID, id string) (*security.Key, error) {
	s.tenantID = tenantID
	return &security.Key{ID: id}, nil
}
func (s *scopedKeyRecorder) Create(_ context.Context, tenantID string, input security.CreateKey) (*security.Key, error) {
	s.tenantID = tenantID
	return &security.Key{ID: "sk-1", LoginName: input.LoginName, PublicKey: input.PublicKey}, nil
}
func (s *scopedKeyRecorder) DeletePublicKey(_ context.Context, tenantID, id, version string) error {
	s.tenantID = tenantID
	return nil
}

func TestCorePublicKeyRoutesBindExplicitTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const business = "te-0000000000000001"
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(security.CreateKey{LoginName: "alice", PublicKey: string(ssh.MarshalAuthorizedKey(key))})
	if err != nil {
		t.Fatal(err)
	}
	store := &scopedKeyRecorder{}
	server := NewServer(DefaultConfig())
	server.securityKeys = store
	r := gin.New()
	core := r.Group("/api/core/v1", func(c *gin.Context) { c.Set(ContextKeyCertMeta, map[string]string{apis.MetaPermissionAdmin: "true"}) })
	server.registerPublicKeyRoutes(core)
	for _, tc := range []struct {
		prefix, query, tenantID string
		invalid                 bool
	}{
		{prefix: "/ssh-public-keys", tenantID: "default"},
		{prefix: "/tenants/default/ssh-public-keys", tenantID: "default"},
		{prefix: "/tenants/" + business + "/ssh-public-keys", tenantID: business},
		{prefix: "/tenants/bad/ssh-public-keys", invalid: true},
		{prefix: "/ssh-public-keys", query: "?tenantId=" + business, invalid: true},
		{prefix: "/tenants/" + business + "/ssh-public-keys", query: "?tenantId=default", invalid: true},
	} {
		for _, item := range []struct {
			method, path string
			code         int
		}{
			{http.MethodGet, "", 200}, {http.MethodPost, "", 201}, {http.MethodGet, "/sk-1", 200}, {http.MethodDelete, "/sk-1", 204},
		} {
			store.tenantID = ""
			req := httptest.NewRequest(item.method, "/api/core/v1"+tc.prefix+item.path+tc.query, bytes.NewReader(body))
			req.Header.Set("If-Match", "test")
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			want := item.code
			if tc.invalid {
				want = http.StatusBadRequest
			}
			if w.Code != want || store.tenantID != tc.tenantID {
				t.Fatalf("%s %s: HTTP %d tenant=%q; want %d %q", item.method, req.URL, w.Code, store.tenantID, want, tc.tenantID)
			}
		}
	}
}

func TestStandaloneKeyManagerConditionalPolicy(t *testing.T) {
	server := NewServer(DefaultConfig())
	server.securityKeys = security.NewSecretKeys(fake.NewSimpleClientset().CoreV1().Secrets("management"))
	r := gin.New()
	server.registerPublicKeyRoutes(r.Group("/api/core/v1", func(c *gin.Context) { c.Set(ContextKeyCertMeta, map[string]string{apis.MetaPermissionAdmin: "true"}) }))
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	key, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)
	body := map[string]any{"loginName": "device", "managedBy": "another-service", "managerConfig": map[string]string{"opaque": "keep"}, "publicKey": string(ssh.MarshalAuthorizedKey(key))}
	call := func(method, path, version string, want int) []byte {
		t.Helper()
		data, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(method, "/api/core/v1/tenants/default/ssh-public-keys"+path, bytes.NewReader(data))
		req.Header.Set("If-Match", version)
		out := httptest.NewRecorder()
		r.ServeHTTP(out, req)
		require.Equal(t, want, out.Code, out.Body.String())
		return out.Body.Bytes()
	}
	for _, field := range []string{"status", "updatedAt", "version", "id", "tenantID", "ownerId"} {
		body[field] = nil
		call("POST", "", "", 400)
		delete(body, field)
	}
	body["accessPolicy"] = gin.H{"unknown": gin.H{}}
	call("POST", "", "", 400)
	body["accessPolicy"] = gin.H{"loginPodSelector": gin.H{}}
	var registered security.Key
	require.NoError(t, json.Unmarshal(call("POST", "", "", 201), &registered))
	require.True(t, registered.AccessPolicy.Allows(true, nil))
	path := "/" + registered.ID
	body["accessPolicy"] = gin.H{"loginPodSelector": nil}
	call("PATCH", path, "", 400)
	call("PATCH", path, registered.Version, 204)
	call("PATCH", path, registered.Version, 409)
	call("DELETE", path, registered.Version, 409)
	var current security.Key
	require.NoError(t, json.Unmarshal(call("GET", path, "", 200), &current))
	require.JSONEq(t, `{"opaque":"keep"}`, string(current.ManagerConfig))
	require.False(t, current.AccessPolicy.Allows(true, nil))
	call("DELETE", path, current.Version, 204)
	call("GET", path, "", 404)
}
