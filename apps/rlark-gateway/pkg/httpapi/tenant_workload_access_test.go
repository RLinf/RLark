package httpapi

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

const workloadAPIPrefix = "/api/v1/rlinf.io/v1alpha1"

func TestPlatformOperatorWorkloadRoutes(t *testing.T) {
	for _, mode := range []string{"single-tenant", "store-backed"} {
		t.Run(mode, func(t *testing.T) {
			g := NewGateway(Config{})
			if mode == "store-backed" {
				store := newFakeTenancyStores()
				seedActiveTenant(store, tenant.DefaultID)
				g = newTenancyGateway(store)
			}
			job := &api.Job{ObjectMeta: metav1.ObjectMeta{Name: "example", Labels: map[string]string{coretenant.IDLabel: tenant.DefaultID}}}
			client := clientset.NewSimpleClientset(job)
			g.kubeClient, g.accessors = client, registerAccessors(client)
			g.jwtSigningKey = []byte("01234567890123456789012345678901")
			router := gin.New()
			g.RegisterRoutes(router)
			token, _, err := g.issueJWT("u-root", "root", roleAdmin)
			require.NoError(t, err)

			for _, selected := range []string{"", tenant.DefaultID} {
				headers := map[string]string{"Authorization": "Bearer " + token}
				if selected != "" {
					headers[tenantHeader] = selected
				}
				read := doJSONWithHeaders(t, router, http.MethodGet, workloadAPIPrefix+"/jobs/example", nil, headers)
				require.Equal(t, http.StatusOK, read.Code, read.Body.String())
				client.ClearActions()
				for _, route := range []struct{ method, path string }{
					{"POST", "/jobs"},
					{"PUT", "/jobs/example"},
					{"PATCH", "/jobs/example"},
					{"DELETE", "/jobs/example"},
					{"POST", "/jobs/example/start"},
					{"POST", "/workflows"},
					{"PUT", "/workflows/example"},
					{"PATCH", "/workflows/example"},
					{"DELETE", "/workflows/example"},
					{"POST", "/tasks?namespace=agent"},
					{"PUT", "/tasks/unit?namespace=agent"},
					{"PATCH", "/tasks/unit?namespace=agent"},
					{"DELETE", "/tasks/unit?namespace=agent"},
					{"PATCH", "/pods/worker?namespace=agent"},
					{"GET", "/pods/worker/terminal"},
					{"GET", "/tasks/unit/tensorboard/"},
					{"POST", "/tasks/unit/tensorboard/data"},
				} {
					t.Run("tenant="+selected+"/"+route.method+route.path, func(t *testing.T) {
						response := doJSONWithHeaders(t, router, route.method, workloadAPIPrefix+route.path, nil, headers)
						require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
						require.Equal(t, CodeForbidden, decodeError(t, response).Code)
						require.Empty(t, client.Actions(), "denied workload request reached Kubernetes")
					})
				}
			}
		})
	}
}

func TestOperatorAllocatesNodeAndMemberSubmitsJob(t *testing.T) {
	store := newFakeTenancyStores()
	seedActiveTenant(store, testTenantA)
	seedMembership(store, "u-alice", testTenantA, tenant.RoleMember)
	store.users["u-alice"] = tenant.User{ID: "u-alice", Username: "alice", Status: tenant.UserStatusActive, PlatformRole: "user"}
	g := newTenancyGateway(store)
	node := placementNode("gpu-a", map[string]string{"kubernetes.io/hostname": "gpu-a"})
	node.Status.Conditions = []metav1.Condition{{Type: api.ConditionTypeSchedulable, Status: metav1.ConditionFalse}}
	cluster := &api.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "compute"},
		Spec:       api.ClusterSpec{AgentNamespace: node.Namespace},
		Status:     api.ClusterStatus{Phase: api.ClusterOnline},
	}
	client := clientset.NewSimpleClientset(cluster, node)
	g.kubeClient, g.accessors = client, registerAccessors(client)
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	router := gin.New()
	g.RegisterRoutes(router)
	admin, _, err := g.issueJWT("u-root", "root", roleAdmin)
	require.NoError(t, err)
	member, _, err := g.issueJWT("u-alice", "alice", "user")
	require.NoError(t, err)
	adminHeaders := map[string]string{"Authorization": "Bearer " + admin, tenantHeader: testTenantA}
	memberHeaders := map[string]string{"Authorization": "Bearer " + member, tenantHeader: testTenantA}
	job := placementJob(map[string]string{"kubernetes.io/hostname": node.Name}, nil)

	jobs := workloadAPIPrefix + "/jobs"
	before := doJSONWithHeaders(t, router, http.MethodPost, jobs, job, memberHeaders)
	require.Equal(t, http.StatusForbidden, before.Code, before.Body.String())

	bindings := "/api/v1/tenants/" + testTenantA + "/usage-bindings"
	allocation := usageBindingRequest{ResourceKind: "Node", ResourceName: node.Name, AllowedOperations: []string{tenant.BindingOperationSchedule}}
	granted := doJSONWithHeaders(t, router, http.MethodPost, bindings, allocation, adminHeaders)
	require.Equal(t, http.StatusCreated, granted.Code, granted.Body.String())
	var binding tenant.UsageBinding
	decodeBody(t, granted, &binding)
	require.Equal(t, testTenantA, binding.TenantID)
	require.Equal(t, "u-root", binding.CreatedBy)

	denied := doJSONWithHeaders(t, router, http.MethodPost, jobs, job, adminHeaders)
	require.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())

	blocked := doJSONWithHeaders(t, router, http.MethodPost, jobs, job, memberHeaders)
	require.Equal(t, http.StatusConflict, blocked.Code, blocked.Body.String())
	node.Status.Conditions[0].Status = metav1.ConditionTrue
	_, err = client.RlinfV1alpha1().Nodes(node.Namespace).UpdateStatus(t.Context(), node, metav1.UpdateOptions{})
	require.NoError(t, err)

	created := doJSONWithHeaders(t, router, http.MethodPost, jobs, job, memberHeaders)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var result api.Job
	decodeBody(t, created, &result)
	saved, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), result.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.False(t, saved.Spec.Suspended)
	require.Equal(t, testTenantA, coretenant.IDOf(saved))
	require.Equal(t, "u-alice", saved.Annotations[coretenant.CreatedByAnnotation])
	require.Equal(t, "alice", saved.Annotations[coretenant.CreatedByUsernameAnnotation])

	released := doJSONWithHeaders(t, router, http.MethodDelete, bindings+"/"+binding.ID, nil, adminHeaders)
	require.Equal(t, http.StatusNoContent, released.Code, released.Body.String())
	after := doJSONWithHeaders(t, router, http.MethodPost, jobs, job, memberHeaders)
	require.Equal(t, http.StatusForbidden, after.Code, after.Body.String())
	persisted, err := client.RlinfV1alpha1().Jobs().List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, persisted.Items, 1)
}
