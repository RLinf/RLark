package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func TestTenantConsoleInventory(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	seedActiveTenant(stores, coretenant.DefaultID)
	seedMembership(stores, matrixSubjectB, coretenant.DefaultID, tenant.RoleMember)
	cluster := func(name string) *api.Cluster {
		return &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: api.ClusterSpec{AgentNamespace: name}, Status: api.ClusterStatus{TotalNodes: 80, ReadyNodes: 60, ConnectedNodes: 62, DominantFailureReason: "hidden-node-reason"}}
	}
	node := func(ns, name string) *api.Node {
		return &api.Node{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Annotations: map[string]string{"rlark.io/region": ns, "rlark.io/node-category": "cloud", "rlark.io/gpu-model": name}}, Status: api.NodeStatus{Conditions: []metav1.Condition{{Type: api.ConditionTypeReady, Status: metav1.ConditionTrue}, {Type: api.ConditionTypeAgentConnected, Status: metav1.ConditionTrue}}}}
	}
	objects := []runtime.Object{cluster("guangdong"), cluster("ningxia"), node("guangdong", "gd1"), node("guangdong", "gd2"), node("guangdong", "expired"), node("guangdong", "duplicate"), node("ningxia", "duplicate"), node("ningxia", "nx1")}
	for _, owner := range []string{testTenantA, testTenantB} {
		meta := metav1.ObjectMeta{Name: owner, Labels: map[string]string{coretenant.IDLabel: owner}}
		objects = append(objects, &api.Job{ObjectMeta: meta})
		meta.Namespace = "guangdong"
		objects = append(objects, &api.Task{ObjectMeta: meta, Status: api.TaskStatus{Phase: api.TaskPhaseRunning}})
	}
	grant := func(owner, name string, exp *time.Time) {
		addBinding(stores, tenant.UsageBinding{TenantID: owner, ResourceKind: "Node", ResourceName: name, BindingType: tenant.BindingTypeExclusive, ExpiresAt: exp})
	}
	expired := time.Now().Add(-time.Minute)
	grant(testTenantA, "expired", &expired)
	grant(testTenantA, "gd1", nil)
	grant(testTenantA, "duplicate", nil)
	grant(testTenantB, "nx1", nil)
	g := newMatrixGateway(t, stores, objects...)
	router := func(subject, role string) http.Handler {
		return tenantWriteTestRouter(t, g, subject, role, func(r *gin.Engine) {
			group := r.Group("/", g.tenantGuard(tenant.CapabilityResourceRead))
			group.GET("clusters", g.listClusters)
			group.GET("clusters/:cluster_id", g.getCluster)
			group.GET("nodes", g.handleListNodes)
			group.GET("nodes/:name", g.rlinfv1alpha1GetNode)
			group.GET("jobs", g.handleListJobs)
		})
	}
	user := router(matrixSubjectB, "user")
	get := func(r http.Handler, path, owner string, status int) []byte {
		t.Helper()
		resp := performJSONRequestWithTenant(t, r, http.MethodGet, path, nil, owner)
		require.Equal(t, status, resp.Code, resp.Body.String())
		return resp.Body.Bytes()
	}
	for _, tc := range []struct{ owner, ns, name string }{{testTenantA, "guangdong", "gd1"}, {testTenantB, "ningxia", "nx1"}} {
		var index struct{ Data []ClusterInfo }
		require.NoError(t, json.Unmarshal(get(user, "/clusters", tc.owner, 200), &index))
		require.Len(t, index.Data, 1)
		summary := index.Data[0]
		require.Equal(t, tc.ns, summary.ID)
		require.Equal(t, 1, summary.TotalNodes)
		require.Equal(t, 1, summary.OnlineNodes)
		require.Equal(t, 1, summary.ReadyNodes)
		require.Equal(t, 1, summary.ConnectedNodes)
		require.Empty(t, summary.DominantFailureReason)
		require.Equal(t, []string{tc.name}, summary.GPUModels)
		var detail struct{ Data ClusterDetail }
		require.NoError(t, json.Unmarshal(get(user, "/clusters/"+tc.ns, tc.owner, 200), &detail))
		require.Equal(t, summary, detail.Data.ClusterInfo)
		require.Len(t, detail.Data.Nodes, 1)
		require.Equal(t, tc.name, detail.Data.Nodes[0].Name)
		require.Equal(t, []string{tc.name}, matrixListNames(t, get(user, "/nodes", tc.owner, 200)))
		get(user, "/nodes/"+tc.name+"?namespace="+tc.ns, tc.owner, 200)
		require.Equal(t, []string{tc.owner}, matrixListNames(t, get(user, "/jobs", tc.owner, 200)))
	}
	var gd struct{ Data ClusterDetail }
	require.NoError(t, json.Unmarshal(get(user, "/clusters/guangdong", testTenantA, 200), &gd))
	require.Equal(t, 1, gd.Data.RunningJobs)
	get(user, "/clusters/ningxia", testTenantA, 404)
	get(user, "/nodes/gd2?namespace=guangdong", testTenantA, 404)
	get(user, "/nodes/duplicate?namespace=ningxia", testTenantA, 404)
	require.JSONEq(t, `{"success":true,"data":[]}`, string(get(user, "/clusters", coretenant.DefaultID, 200)))
	require.Empty(t, matrixListNames(t, get(user, "/nodes", coretenant.DefaultID, 200)))
	admin := router("admin-1", roleAdmin)
	require.Len(t, matrixListNames(t, get(admin, "/nodes", "", 200)), 6)
	require.Len(t, matrixListNames(t, get(admin, "/jobs", "", 200)), 2)
	var all struct{ Data []ClusterInfo }
	require.NoError(t, json.Unmarshal(get(admin, "/clusters", "", 200), &all))
	require.Len(t, all.Data, 2)
	require.Equal(t, 80, all.Data[0].TotalNodes)
	grant(testTenantA, "gd2", nil)
	var page struct{ Metadata struct{ Continue string } }
	first := get(user, "/nodes?limit=1", testTenantA, 200)
	require.Equal(t, []string{"gd1"}, matrixListNames(t, first))
	require.NoError(t, json.Unmarshal(first, &page))
	require.NotEmpty(t, page.Metadata.Continue)
	require.Equal(t, []string{"gd2"}, matrixListNames(t, get(user, "/nodes?limit=1&continue="+page.Metadata.Continue, testTenantA, 200)))
	stores.bindings = nil
	get(user, "/clusters/guangdong", testTenantA, 404)
	require.Empty(t, matrixListNames(t, get(user, "/nodes", testTenantA, 200)))
	stores.failing = true
	get(user, "/clusters", testTenantA, 503)
	stores.failing = false
	grant(testTenantA, "gd2", nil)
	require.Equal(t, []string{"gd2"}, matrixListNames(t, get(user, "/nodes", testTenantA, 200)))
}

func TestLegacyDefaultNodes(t *testing.T) {
	cutoff := time.Now().UTC()
	old, future := metav1.NewTime(cutoff.Add(-time.Hour)), metav1.NewTime(cutoff.Add(time.Hour))
	cluster := func(name, ns string, created metav1.Time) *api.Cluster {
		return &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: created}, Spec: api.ClusterSpec{AgentNamespace: ns}}
	}
	node := func(ns, name, owner string, created metav1.Time) *api.Node {
		return &api.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, CreationTimestamp: created, Labels: map[string]string{coretenant.IDLabel: owner}}}
	}
	delisted := cluster("delisted", "delisted", old)
	delisted.Spec.Delisted = true
	conflict := cluster("conflict", "conflict", old)
	conflict.Status.Conditions = []metav1.Condition{{Type: api.ConditionTypeValidated, Reason: "AgentNamespaceConflict", Status: metav1.ConditionFalse}}
	deleting := node("public", "deleting", "", old)
	deleting.DeletionTimestamp = &old
	client := clientset.NewSimpleClientset(
		cluster("cluster", "public", old), delisted, conflict,
		cluster("duplicated", "shared", old), cluster("also-duplicated", "shared", old),
		cluster("new", "new", future),
		node("public", "unlabelled", "", old), node("public", "explicit-default", tenant.DefaultID, old),
		node("public", "other-tenant", "te-other", old), node("public", "new-node", "", future),
		node("public", "missing-time", "", metav1.Time{}), node("public", "unknown-seed-second", "", metav1.NewTime(cutoff.Truncate(time.Second))),
		node("public", "duplicate", "", old), node("orphan", "duplicate", "", future),
		node("orphan", "only-orphan", "", old), node("new", "new-cluster", "", old),
		node("shared", "duplicate-namespace", "", old), node("delisted", "hidden", "", old),
		node("conflict", "conflict", "", old), deleting,
	)
	names, err := LegacyDefaultNodes(t.Context(), client, cutoff)
	require.NoError(t, err)
	require.Equal(t, []string{"explicit-default", "unlabelled"}, names)
}
