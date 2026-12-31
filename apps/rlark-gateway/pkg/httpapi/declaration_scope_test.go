package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gwtenant "github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

func TestDeclarationRoutesUseOnlyTheSelectedTenant(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	g := newMatrixGateway(t, stores)
	seedUser(stores, matrixSubjectB, matrixSubjectB, "user")
	g.config.RegistrySelfService = true
	g.config.StorageURLTTLSeconds = 300
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	token, _, err := g.issueJWT(matrixSubjectB, matrixSubjectB, "user")
	require.NoError(t, err)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Request.Header.Set("Authorization", "Bearer "+token) })
	g.RegisterRoutes(r)
	require.NoError(t, g.ValidateRoutes(r))

	classIDs := []string{"sc-aaaaaaaaaaaaaaaa", "sc-bbbbbbbbbbbbbbbb"}
	registryIDs := []string{"ir-aaaaaaaaaaaaaaaa", "ir-bbbbbbbbbbbbbbbb"}
	for i, owner := range []string{testTenantA, testTenantB} {
		spec, err := normalizeStorageClass(CreateStorageClassRequest{Name: "training", Clusters: []string{"rlark-lab"}, Provider: "Minio", Endpoint: "https://example.test", AccessKeyId: "access", AccessKeySecret: "dummy", Bucket: "bucket"})
		require.NoError(t, err)
		class, err := buildStorageClassReplicationSecret(g.managementNamespace(), classIDs[i], owner, spec)
		require.NoError(t, err)
		_, err = g.rawClient.CoreV1().Secrets(g.managementNamespace()).Create(t.Context(), class, metav1.CreateOptions{})
		require.NoError(t, err)
		cred, err := normalizeImageRegistryCredential("registry", "registry.example.com", "robot", "marker-password", clusterSelection{Mode: clusterSelectionNone})
		require.NoError(t, err)
		registry, err := buildImageRegistryReplicationSecret(g.managementNamespace(), registryIDs[i], owner, cred, cred.ClusterSelection)
		require.NoError(t, err)
		_, err = g.rawClient.CoreV1().Secrets(g.managementNamespace()).Create(t.Context(), registry, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	request := func(method, path string) (int, string) {
		resp := performJSONRequestWithTenant(t, r, method, "/api/v1/"+path, nil, testTenantA)
		return resp.Code, resp.Body.String()
	}
	for _, check := range []struct{ path, id, hidden string }{
		{"storage/storageclass", classIDs[0], classIDs[1]}, {"image-registries", registryIDs[0], registryIDs[1]},
	} {
		status, body := request(http.MethodGet, check.path)
		require.Equal(t, http.StatusOK, status)
		require.Contains(t, body, check.id)
		require.NotContains(t, body, check.hidden)
		require.NotContains(t, body, "marker-password")
	}
	for _, test := range []struct{ method, path string }{
		{"GET", "storage/storageclass/" + classIDs[1]},
		{"PUT", "storage/storageclass/" + classIDs[1]},
		{"DELETE", "storage/storageclass/" + classIDs[1]},
		{"GET", "storage/storageclass/" + classIDs[1] + "/list"},
		{"POST", "storage/storageclass/" + classIDs[1] + "/upload"},
		{"GET", "storage/storageclass/" + classIDs[1] + "/object/results.txt"},
		{"DELETE", "storage/storageclass/" + classIDs[1] + "/object/results.txt"},
		{"GET", "image-registries/" + registryIDs[1]},
		{"PUT", "image-registries/" + registryIDs[1]},
		{"DELETE", "image-registries/" + registryIDs[1]},
	} {
		status, body := request(test.method, test.path)
		require.Equalf(t, http.StatusNotFound, status, "%s %s", test.method, test.path)
		require.Equal(t, CodeResourceNotFound, decodeErrorCode(t, []byte(body)))
	}
	status, body := request("GET", "storage/storageclass/training/object/results.txt?expire=3600")
	require.Equal(t, http.StatusOK, status, body)
	require.Contains(t, body, "X-Amz-Expires=300")
	events, err := stores.ListTenantEvents(t.Context(), testTenantA, 5)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, matrixSubjectB, events[0].Actor)
	require.Contains(t, string(events[0].Payload), classIDs[0])
	require.NotContains(t, string(events[0].Payload), "Signature")
	status, _ = request("GET", "storage/storageclass/training/list?prefix=../")
	require.Equal(t, http.StatusBadRequest, status)
	status, _ = request("GET", "storage/storageclass/training/object/results.txt?expire=-1")
	require.Equal(t, http.StatusBadRequest, status)
	g.config.RegistrySelfService = false
	status, _ = request("GET", "image-registries")
	require.Equal(t, http.StatusOK, status)
	status, _ = request("POST", "image-registries")
	require.Equal(t, http.StatusForbidden, status)
	stores.mu.Lock()
	stores.tenants[testTenantA] = gwtenant.Tenant{ID: testTenantA, Status: gwtenant.StatusSuspended}
	stores.mu.Unlock()
	status, body = request("DELETE", "storage/storageclass/training")
	require.Equal(t, http.StatusForbidden, status)
	require.Contains(t, body, "TENANT_SUSPENDED")
	stores.mu.Lock()
	stores.failing = true
	stores.mu.Unlock()
	status, _ = request("GET", "storage/storageclass/training")
	require.Equal(t, http.StatusServiceUnavailable, status)
}

func TestRouteDeclarationsRequiredAtStartup(t *testing.T) {
	g := NewGateway(DefaultConfig())
	r := gin.New()
	g.RegisterRoutes(r)
	require.ErrorContains(t, g.ValidateRoutes(r), "tenant store")
	g.SetTenancy(newFakeTenancyStores())
	require.NoError(t, g.ValidateRoutes(r))
	r.GET("/missing", func(c *gin.Context) { c.JSON(200, json.RawMessage("{}")) })
	require.ErrorContains(t, g.ValidateRoutes(r), "GET /missing")
}
