package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

const (
	writeTestTenantID = "te-0123456789abcdef"
	writeTestSubject  = "alice"
	writeTestUserID   = "tu-0123456789abcdef"
	writeTestOwner    = "te-fedcba9876543210"
)

// newWriteIdentityGateway builds a tenant-aware gateway whose remaining
// collaborators (management Secrets, creator lookup) are in-memory. Tests that
// exercise the legacy single-tenant path must not use it.
func newWriteIdentityGateway(t *testing.T, stores *fakeTenancyStores) *Gateway {
	t.Helper()
	g := newTenancyGateway(stores)
	g.config = Config{KubeClientConfig: configs.KubernetesClientConfig{Namespace: "management"}}
	g.rawClient = fake.NewSimpleClientset()
	stores.users[writeTestSubject] = tenant.User{ID: writeTestUserID, Username: writeTestSubject, Status: tenant.UserStatusActive}
	return g
}

// performJSONRequestWithTenant behaves like performJSONRequest but also sends
// the explicit current-tenant selection header.
func performJSONRequestWithTenant(t *testing.T, handler http.Handler, method, target string, body any, header string) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, target, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenantHeader, header)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func tenantWriteTestRouter(t *testing.T, g *Gateway, subject, role string, register func(*gin.Engine)) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(authSubjectKey, subject)
		c.Set(authRoleKey, role)
	})
	register(r)
	return r
}

func storageClassCreateRequest() map[string]any {
	return map[string]any{
		"name": "object-storage", "clusters": []string{"rlark-cluster-a"}, "provider": "Minio",
		"endpoint": "https://minio.example.com", "access_key_id": "access", "access_key_secret": "secret", "bucket": "bucket",
	}
}

func imageRegistryCreateRequest() map[string]any {
	return map[string]any{
		"name": "Harbor", "registry": "https://harbor.example.com/", "username": "robot", "password": "secret",
		"clusterSelection": map[string]any{"mode": "None", "clusters": []string{}},
	}
}

func decodeErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var parsed struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(body, &parsed))
	return parsed.Code
}

// seedWritableTenant seeds an Active tenant plus an Active membership carrying
// the resource-write capability.
func seedWritableTenant(stores *fakeTenancyStores) {
	seedTenant(stores, writeTestTenantID, tenant.StatusActive, time.Now().Add(-time.Hour))
	seedMembership(stores, writeTestSubject, writeTestTenantID, tenant.RoleMember)
}

func TestCreateStorageClassRecordsResolvedTenant(t *testing.T) {
	originalValidate := validateStorageClassCredentials
	validateStorageClassCredentials = func(_ context.Context, _ storedStorageClass) error { return nil }
	t.Cleanup(func() { validateStorageClassCredentials = originalValidate })

	stores := newFakeTenancyStores()
	seedWritableTenant(stores)
	g := newWriteIdentityGateway(t, stores)
	router := tenantWriteTestRouter(t, g, writeTestSubject, "user", func(r *gin.Engine) {
		r.POST("/storage", g.createStorageClass)
	})

	response := performJSONRequestWithTenant(t, router, http.MethodPost, "/storage", storageClassCreateRequest(), writeTestTenantID)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	secrets, err := g.rawClient.CoreV1().Secrets("management").List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, secrets.Items, 1)
	created := secrets.Items[0]
	assert.Equal(t, writeTestTenantID, coretenant.IDOf(&created))
	assert.Equal(t, writeTestUserID, created.Annotations[coretenant.CreatedByAnnotation])
	assert.Equal(t, writeTestSubject, created.Annotations[coretenant.CreatedByUsernameAnnotation])
}

func TestCreateStorageClassRejectsAdminWithoutSelectedTenant(t *testing.T) {
	originalValidate := validateStorageClassCredentials
	validateStorageClassCredentials = func(_ context.Context, _ storedStorageClass) error { return nil }
	t.Cleanup(func() { validateStorageClassCredentials = originalValidate })

	stores := newFakeTenancyStores()
	g := newWriteIdentityGateway(t, stores)
	router := tenantWriteTestRouter(t, g, "admin", "admin", func(r *gin.Engine) {
		r.POST("/storage", g.createStorageClass)
	})

	response := performJSONRequest(t, router, http.MethodPost, "/storage", storageClassCreateRequest())
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	assert.Equal(t, CodeInvalidArgument, decodeErrorCode(t, response.Body.Bytes()))
	assert.Contains(t, response.Body.String(), tenantHeader, "the error must name the selection header")

	secrets, err := g.rawClient.CoreV1().Secrets("management").List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, secrets.Items, "a rejected write must not persist a declaration")
}

func TestCreateStorageClassRejectsUnknownOrForeignTenant(t *testing.T) {
	originalValidate := validateStorageClassCredentials
	validateStorageClassCredentials = func(_ context.Context, _ storedStorageClass) error { return nil }
	t.Cleanup(func() { validateStorageClassCredentials = originalValidate })

	tests := []struct {
		name   string
		header string
		seed   func(*fakeTenancyStores)
		status int
		code   string
	}{
		{
			name:   "not a member",
			header: writeTestOwner,
			seed: func(f *fakeTenancyStores) {
				seedTenant(f, writeTestOwner, tenant.StatusActive, time.Now())
			},
			status: http.StatusNotFound,
			code:   CodeResourceNotFound,
		},
		{
			name:   "tenant not found",
			header: "te-00000000000000ff",
			seed:   func(*fakeTenancyStores) {},
			status: http.StatusNotFound,
			code:   CodeResourceNotFound,
		},
		{
			name:   "malformed identifier",
			header: "not-a-tenant",
			seed:   func(*fakeTenancyStores) {},
			status: http.StatusBadRequest,
			code:   CodeInvalidArgument,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stores := newFakeTenancyStores()
			seedWritableTenant(stores)
			tt.seed(stores)
			g := newWriteIdentityGateway(t, stores)
			router := tenantWriteTestRouter(t, g, writeTestSubject, "user", func(r *gin.Engine) {
				r.POST("/storage", g.createStorageClass)
			})

			response := performJSONRequestWithTenant(t, router, http.MethodPost, "/storage", storageClassCreateRequest(), tt.header)
			require.Equal(t, tt.status, response.Code, response.Body.String())
			assert.Equal(t, tt.code, decodeErrorCode(t, response.Body.Bytes()))

			secrets, err := g.rawClient.CoreV1().Secrets("management").List(context.Background(), metav1.ListOptions{})
			require.NoError(t, err)
			assert.Empty(t, secrets.Items)
		})
	}
}

func TestCreateStorageClassRejectsSuspendedTenant(t *testing.T) {
	originalValidate := validateStorageClassCredentials
	validateStorageClassCredentials = func(_ context.Context, _ storedStorageClass) error { return nil }
	t.Cleanup(func() { validateStorageClassCredentials = originalValidate })

	stores := newFakeTenancyStores()
	seedTenant(stores, writeTestTenantID, tenant.StatusSuspended, time.Now().Add(-time.Hour))
	seedMembership(stores, writeTestSubject, writeTestTenantID, tenant.RoleMember)
	g := newWriteIdentityGateway(t, stores)
	router := tenantWriteTestRouter(t, g, writeTestSubject, "user", func(r *gin.Engine) {
		r.POST("/storage", g.createStorageClass)
	})

	response := performJSONRequestWithTenant(t, router, http.MethodPost, "/storage", storageClassCreateRequest(), writeTestTenantID)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Equal(t, CodeTenantSuspended, decodeErrorCode(t, response.Body.Bytes()))

	secrets, err := g.rawClient.CoreV1().Secrets("management").List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, secrets.Items)
}

func TestCreateImageRegistryRecordsResolvedTenant(t *testing.T) {
	stores := newFakeTenancyStores()
	seedWritableTenant(stores)
	g := newWriteIdentityGateway(t, stores)
	router := tenantWriteTestRouter(t, g, writeTestSubject, "user", func(r *gin.Engine) {
		r.POST("/image-registries", g.handleCreateImageRegistry)
	})

	response := performJSONRequestWithTenant(t, router, http.MethodPost, "/image-registries", imageRegistryCreateRequest(), writeTestTenantID)
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())

	secrets, err := g.rawClient.CoreV1().Secrets("management").List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, secrets.Items, 1)
	created := secrets.Items[0]
	assert.Equal(t, writeTestTenantID, coretenant.IDOf(&created))
	assert.Equal(t, writeTestUserID, created.Annotations[coretenant.CreatedByAnnotation])
	assert.Equal(t, writeTestSubject, created.Annotations[coretenant.CreatedByUsernameAnnotation])
}

func TestCreateImageRegistryRejectsAdminWithoutSelectedTenant(t *testing.T) {
	stores := newFakeTenancyStores()
	g := newWriteIdentityGateway(t, stores)
	router := tenantWriteTestRouter(t, g, "admin", "admin", func(r *gin.Engine) {
		r.POST("/image-registries", g.handleCreateImageRegistry)
	})

	response := performJSONRequest(t, router, http.MethodPost, "/image-registries", imageRegistryCreateRequest())
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	assert.Equal(t, CodeInvalidArgument, decodeErrorCode(t, response.Body.Bytes()))

	secrets, err := g.rawClient.CoreV1().Secrets("management").List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, secrets.Items)
}

func TestCreateStorageClassLegacyPathKeepsDefaultTenant(t *testing.T) {
	originalValidate := validateStorageClassCredentials
	validateStorageClassCredentials = func(_ context.Context, _ storedStorageClass) error { return nil }
	t.Cleanup(func() { validateStorageClassCredentials = originalValidate })

	// No tenancy resolver and no user directory: the pre-tenant behaviour records
	// the default tenant and the token subject and must stay intact.
	g := &Gateway{
		config:    Config{KubeClientConfig: configs.KubernetesClientConfig{Namespace: "management"}},
		rawClient: fake.NewSimpleClientset(),
	}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set(authSubjectKey, "legacy-user") })
	router.POST("/storage", g.createStorageClass)

	response := performJSONRequest(t, router, http.MethodPost, "/storage", storageClassCreateRequest())
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	secrets, err := g.rawClient.CoreV1().Secrets("management").List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, secrets.Items, 1)
	created := secrets.Items[0]
	assert.Equal(t, coretenant.DefaultID, coretenant.IDOf(&created))
	assert.Equal(t, "legacy-user", created.Annotations[coretenant.CreatedByAnnotation])
	assert.NotContains(t, created.Annotations, coretenant.CreatedByUsernameAnnotation)
}
