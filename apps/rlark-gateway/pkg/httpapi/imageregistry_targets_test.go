package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	gwtenant "github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
)

func TestTenantRegistryMemberMaintenanceAndOperatorReadOnly(t *testing.T) {
	stores := newFakeTenancyStores()
	seedActiveTenant(stores, testTenantA)
	cluster := &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "Guangdong"}, Spec: api.ClusterSpec{AgentNamespace: "rlark-guangdong"}}
	node := &api.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", Namespace: cluster.Spec.AgentNamespace}}
	g := newMatrixGateway(t, stores, cluster, node)
	g.config.RegistrySelfService = DefaultConfig().RegistrySelfService
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	binding, err := stores.CreateUsageBinding(t.Context(), gwtenant.UsageBinding{TenantID: testTenantA, ResourceKind: "Node", ResourceName: node.Name, BindingType: gwtenant.BindingTypeExclusive, AllowedOperations: []string{gwtenant.BindingOperationUse, gwtenant.BindingOperationSchedule}})
	require.NoError(t, err)
	for _, id := range []string{"member-a", "member-b"} {
		stores.users[id] = gwtenant.User{ID: id, Username: id, PlatformRole: "user", Status: gwtenant.UserStatusActive}
		seedMembership(stores, id, testTenantA, gwtenant.RoleMember)
	}
	stores.users["operator"] = gwtenant.User{ID: "operator", Username: "operator", PlatformRole: roleAdmin, Status: gwtenant.UserStatusActive}

	request := func(user, method, id string, payload any, targetTenant string) *httptest.ResponseRecorder {
		t.Helper()
		token, _, err := g.issueJWT(user, user, stores.users[user].PlatformRole)
		require.NoError(t, err)
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Request.Header.Set("Authorization", "Bearer "+token) })
		g.RegisterRoutes(r)
		return performJSONRequestWithTenant(t, r, method, "/api/v1/image-registries"+id, payload, targetTenant)
	}
	data := imageRegistryCreateRequest()
	data["clusterSelection"] = clusterSelection{Mode: clusterSelectionSelected, Clusters: []string{"ningxia"}}
	denied := request("member-a", http.MethodPost, "", data, testTenantA)
	require.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())

	data["clusterSelection"] = clusterSelection{Mode: clusterSelectionAll}
	created := request("member-a", http.MethodPost, "", data, testTenantA)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var item imageRegistryItem
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &item))
	require.Equal(t, testTenantA, item.TenantID)
	require.Equal(t, clusterSelectionAll, item.ClusterSelection.Mode)
	require.NotContains(t, created.Body.String(), `"password"`)
	path := "/" + item.ID
	readTargets := func() []string {
		s, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).Get(t.Context(), imageRegistryReplicationName(item.ID), metav1.GetOptions{})
		require.NoError(t, err)
		declaration, err := distribution.Parse(s.Data)
		require.NoError(t, err)
		return declaration.Config.Targets.Namespaces.Include
	}
	require.Equal(t, []string{"rlark-guangdong"}, readTargets())
	for _, selected := range []string{"", testTenantA} {
		for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			sub := path
			if m == http.MethodPost {
				sub = ""
			}
			r := request("operator", m, sub, data, selected)
			require.Equalf(t, http.StatusForbidden, r.Code, "%s: %s", m, r.Body.String())
		}
		r := request("operator", http.MethodGet, path, nil, selected)
		require.Equal(t, http.StatusOK, r.Code, r.Body.String())
		require.NotContains(t, r.Body.String(), `"password"`)
	}
	delete(data, "password")
	data["name"] = "shared"
	data["clusterSelection"] = clusterSelection{Mode: clusterSelectionSelected, Clusters: []string{"guangdong"}}
	saved := request("member-b", http.MethodPut, path, data, testTenantA)
	require.Equal(t, http.StatusOK, saved.Code, saved.Body.String())
	require.Contains(t, saved.Body.String(), "shared")
	require.NoError(t, stores.DeleteUsageBinding(t.Context(), binding.ID))
	require.NoError(t, g.syncRegistryTargets(t.Context()))
	require.Equal(t, []string{imageRegistryNoTargetsPattern}, readTargets())
	_, err = stores.CreateUsageBinding(t.Context(), *binding)
	require.NoError(t, err)
	require.NoError(t, g.syncRegistryTargets(t.Context()))
	require.Equal(t, []string{"rlark-guangdong"}, readTargets())
	g.config.RegistrySelfService = false
	require.Equal(t, http.StatusForbidden, request("member-b", http.MethodDelete, path, nil, testTenantA).Code)
	g.config.RegistrySelfService = true
	require.Equal(t, http.StatusAccepted, request("member-b", http.MethodDelete, path, nil, testTenantA).Code)
}
