package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

const (
	// Tenant identifiers must carry the "te-" prefix and 16 lowercase hex
	// characters so that tenant.ValidateID accepts them in a header.
	testTenantA = "te-aaaaaaaaaaaaaaaa"
	testTenantB = "te-bbbbbbbbbbbbbbbb"
)

// newUsageBindingTestRouter mounts only the allocation routes. The handlers
// under test are additive to the tenant administration surface, so they get a
// dedicated router instead of widening the shared administration fixture.
func newUsageBindingTestRouter(g *Gateway, subject, role string) *gin.Engine {
	if g.kubeClient == nil {
		g.kubeClient = clientset.NewSimpleClientset()
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(log.RequestIDMiddleware())
	r.Use(func(c *gin.Context) {
		c.Set(authSubjectKey, subject)
		c.Set(authRoleKey, role)
	})

	tenants := r.Group("/api/v1/tenants")
	{
		tenants.GET("/:id/usage-bindings", g.handleListUsageBindings)
		tenants.POST("/:id/usage-bindings", g.handleCreateUsageBinding)
		tenants.DELETE("/:id/usage-bindings/:bindingId", g.handleDeleteUsageBinding)
	}
	return r
}

// seedActiveTenant registers an Active tenant created at a fixed instant so
// that fallback selection is deterministic.
func seedActiveTenant(f *fakeTenancyStores, id string) {
	seedTenant(f, id, tenant.StatusActive, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
}

func TestCreateUsageBindingDefaultsToShared(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)

	w := doJSONWithHeaders(t, r, http.MethodPost,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings",
		map[string]any{"resourceKind": "Node", "resourceName": "n1"}, nil)

	require.Equal(t, http.StatusCreated, w.Code)
	var binding tenant.UsageBinding
	decodeBody(t, w, &binding)
	require.NotEmpty(t, binding.ID)
	require.Equal(t, "Node", binding.ResourceKind)
	require.Equal(t, "n1", binding.ResourceName)
	require.Equal(t, testTenantA, binding.TenantID)
	require.Equal(t, tenant.BindingTypeShared, binding.BindingType)
	require.Equal(t, "admin-1", binding.CreatedBy)
	require.Equal(t, []string{tenant.BindingOperationUse}, binding.AllowedOperations)
	require.Nil(t, binding.ExpiresAt)
}

func TestCreateUsageBindingHonoursExplicitAllocation(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)

	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	w := doJSONWithHeaders(t, r, http.MethodPost,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings",
		map[string]any{
			"resourceKind":      "Domain",
			"resourceName":      "d1",
			"bindingType":       "exclusive",
			"allowedOperations": []string{"use", "schedule"},
			"expiresAt":         expires.Format(time.RFC3339),
		}, nil)

	require.Equal(t, http.StatusCreated, w.Code)
	var binding tenant.UsageBinding
	decodeBody(t, w, &binding)
	require.Equal(t, tenant.BindingTypeExclusive, binding.BindingType)
	require.Equal(t, []string{tenant.BindingOperationUse, tenant.BindingOperationSchedule}, binding.AllowedOperations)
	require.NotNil(t, binding.ExpiresAt)
	require.True(t, binding.ExpiresAt.Equal(expires))
}

// TestCreateUsageBindingValidation checks the field-level contract: every
// rejected field is named in Details so the UI can highlight exactly one input.
func TestCreateUsageBindingValidation(t *testing.T) {
	cases := []struct {
		name      string
		body      map[string]any
		wantField string
	}{
		{
			name:      "unknown resource kind",
			body:      map[string]any{"resourceKind": "Job", "resourceName": "n1"},
			wantField: "resourceKind",
		},
		{
			name:      "missing resource name",
			body:      map[string]any{"resourceKind": "Node", "resourceName": "   "},
			wantField: "resourceName",
		},
		{
			name:      "unknown binding type",
			body:      map[string]any{"resourceKind": "Node", "resourceName": "n1", "bindingType": "exclusive-ish"},
			wantField: "bindingType",
		},
		{
			name:      "unknown operation",
			body:      map[string]any{"resourceKind": "Node", "resourceName": "n1", "allowedOperations": []string{"delete"}},
			wantField: "allowedOperations",
		},
		{
			name:      "unparseable expiry",
			body:      map[string]any{"resourceKind": "Node", "resourceName": "n1", "expiresAt": "tomorrow"},
			wantField: "expiresAt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeTenancyStores()
			seedActiveTenant(f, testTenantA)
			g := newTenancyGateway(f)
			r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)

			w := doJSONWithHeaders(t, r, http.MethodPost,
				"/api/v1/tenants/"+testTenantA+"/usage-bindings", tc.body, nil)

			require.Equal(t, http.StatusBadRequest, w.Code)
			resp := decodeError(t, w)
			require.Equal(t, CodeInvalidArgument, resp.Code)
			require.Equal(t, tc.wantField, resp.Details["field"])
			require.Empty(t, f.bindings, "a rejected request must not write a binding")
		})
	}
}

func TestCreateUsageBindingRejectsMalformedBody(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)

	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings", strings.NewReader("{"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, CodeInvalidRequestBody, decodeError(t, w).Code)
}

func TestCreateUsageBindingRequiresPlatformOperator(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedMembership(f, "alice", testTenantA, tenant.RoleMember)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "alice", "user")

	w := doJSONWithHeaders(t, r, http.MethodPost,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings",
		map[string]any{"resourceKind": "Node", "resourceName": "n1"}, nil)

	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, CodeForbidden, decodeError(t, w).Code)
	require.Empty(t, f.bindings)
}

func TestDeleteUsageBindingRequiresPlatformOperator(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedMembership(f, "alice", testTenantA, tenant.RoleMember)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "alice", "user")

	w := doJSONWithHeaders(t, r, http.MethodDelete,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings/ub-1", nil, nil)

	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, CodeForbidden, decodeError(t, w).Code)
}

func TestCreateUsageBindingRejectsDuplicateAllocation(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)

	body := map[string]any{"resourceKind": "Node", "resourceName": "n1"}
	path := "/api/v1/tenants/" + testTenantA + "/usage-bindings"
	require.Equal(t, http.StatusCreated, doJSONWithHeaders(t, r, http.MethodPost, path, body, nil).Code)

	w := doJSONWithHeaders(t, r, http.MethodPost, path, body, nil)
	require.Equal(t, http.StatusConflict, w.Code)
	require.Equal(t, CodeConflict, decodeError(t, w).Code)
}

func TestListUsageBindingsReturnsTenantBindings(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedActiveTenant(f, testTenantB)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)

	require.Equal(t, http.StatusCreated, doJSONWithHeaders(t, r, http.MethodPost,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings",
		map[string]any{"resourceKind": "Node", "resourceName": "n1"}, nil).Code)
	require.Equal(t, http.StatusCreated, doJSONWithHeaders(t, r, http.MethodPost,
		"/api/v1/tenants/"+testTenantB+"/usage-bindings",
		map[string]any{"resourceKind": "Node", "resourceName": "n2"}, nil).Code)

	w := doJSONWithHeaders(t, r, http.MethodGet,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings", nil, nil)

	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Items []tenant.UsageBinding `json:"items"`
	}
	decodeBody(t, w, &resp)
	require.Len(t, resp.Items, 1)
	require.Equal(t, "n1", resp.Items[0].ResourceName)
	require.Equal(t, testTenantA, resp.Items[0].TenantID)
}

func TestDeleteUsageBindingIsNotRepeatable(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)

	created := doJSONWithHeaders(t, r, http.MethodPost,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings",
		map[string]any{"resourceKind": "Node", "resourceName": "n1"}, nil)
	require.Equal(t, http.StatusCreated, created.Code)
	var binding tenant.UsageBinding
	decodeBody(t, created, &binding)

	path := "/api/v1/tenants/" + testTenantA + "/usage-bindings/" + binding.ID
	deleted := doJSONWithHeaders(t, r, http.MethodDelete, path, nil, nil)
	require.Equal(t, http.StatusNoContent, deleted.Code)
	require.Empty(t, deleted.Body.String())

	again := doJSONWithHeaders(t, r, http.MethodDelete, path, nil, nil)
	require.Equal(t, http.StatusNotFound, again.Code)
	require.Equal(t, CodeResourceNotFound, decodeError(t, again).Code)
}

// TestDeleteUsageBindingCannotCrossTenant proves the route isolates binding
// identifiers by tenant: a binding of another tenant is unreachable, so a
// mistyped path cannot release an allocation it never addressed.
func TestDeleteUsageBindingCannotCrossTenant(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedActiveTenant(f, testTenantB)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)

	created := doJSONWithHeaders(t, r, http.MethodPost,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings",
		map[string]any{"resourceKind": "Node", "resourceName": "n1"}, nil)
	require.Equal(t, http.StatusCreated, created.Code)
	var binding tenant.UsageBinding
	decodeBody(t, created, &binding)

	w := doJSONWithHeaders(t, r, http.MethodDelete,
		"/api/v1/tenants/"+testTenantB+"/usage-bindings/"+binding.ID, nil, nil)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, CodeResourceNotFound, decodeError(t, w).Code)
	require.Len(t, f.bindings, 1, "the binding must survive a cross-tenant delete")
}

func TestUsageBindingsRequireConfiguredTenancy(t *testing.T) {
	g := &Gateway{tenants: coretenant.StaticProvider{}}
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)

	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/tenants/" + testTenantA + "/usage-bindings"},
		{http.MethodPost, "/api/v1/tenants/" + testTenantA + "/usage-bindings"},
		{http.MethodDelete, "/api/v1/tenants/" + testTenantA + "/usage-bindings/ub-1"},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			w := doJSONWithHeaders(t, r, tc.method, tc.path, map[string]any{"resourceKind": "Node", "resourceName": "n1"}, nil)
			require.Equal(t, http.StatusNotImplemented, w.Code)
			require.Equal(t, CodeNotConfigured, decodeError(t, w).Code)
		})
	}
}

func TestUsageBindingsReportStoreOutage(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	g := newTenancyGateway(f)
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)
	f.setFailing(true)

	w := doJSONWithHeaders(t, r, http.MethodGet,
		"/api/v1/tenants/"+testTenantA+"/usage-bindings", nil, nil)

	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, CodeServiceUnavailable, decodeError(t, w).Code)
}

// TestAttachUsageBindingsDropsExpiredAndMergesTenants covers the visibility
// rule that a binding stops granting access when it expires, independent of how
// long the process cached it, and that a caller sees the union over its tenants.
func TestAttachUsageBindingsDropsExpiredAndMergesTenants(t *testing.T) {
	f := newFakeTenancyStores()
	past := time.Now().Add(-time.Minute)
	future := time.Now().Add(time.Hour)
	f.bindings = []tenant.UsageBinding{
		{ID: "ub-1", ResourceKind: "Node", ResourceName: "n1", TenantID: testTenantA, BindingType: tenant.BindingTypeShared},
		{ID: "ub-2", ResourceKind: "Node", ResourceName: "n2", TenantID: testTenantA, BindingType: tenant.BindingTypeShared, ExpiresAt: &past},
		{ID: "ub-3", ResourceKind: "Node", ResourceName: "n3", TenantID: testTenantB, BindingType: tenant.BindingTypeShared, ExpiresAt: &future},
		// A Domain binding must not leak into the Node view.
		{ID: "ub-4", ResourceKind: "Domain", ResourceName: "d1", TenantID: testTenantA, BindingType: tenant.BindingTypeShared},
	}
	g := newTenancyGateway(f)

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil)

	scope := tenantScope{tenants: []string{testTenantA, testTenantB}}
	require.NoError(t, g.attachUsageBindings(c, &scope, "nodes"))
	require.Equal(t, map[string]struct{}{"n1": {}, "n3": {}}, scope.bindings["nodes"])
}

// addBinding records an allocation directly in the fake store, bypassing the
// HTTP layer, so that scheduling tests state only the allocation they mean.
func addBinding(f *fakeTenancyStores, b tenant.UsageBinding) {
	f.bindings = append(f.bindings, b)
}

// newSchedulingContext builds a gin context carrying the caller identity that
// validateTenantJobScheduling reads.
func newSchedulingContext(subject, role string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/jobs", nil)
	c.Set(authSubjectKey, subject)
	c.Set(authRoleKey, role)
	return c, w
}

func nodeWithLabels(name string, labels map[string]string) *rlarkiov1alpha1.Node {
	return &rlarkiov1alpha1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status:     rlarkiov1alpha1.NodeStatus{ObservedNodeLabels: labels},
	}
}

func jobSelectingNode(domain string) *rlarkiov1alpha1.Job {
	return &rlarkiov1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j1", Labels: map[string]string{coretenant.IDLabel: testTenantA}},
		Spec: rlarkiov1alpha1.JobSpec{
			Domain: domain,
			Tasks: []rlarkiov1alpha1.JobTaskTemplate{{
				TaskSpec: rlarkiov1alpha1.TaskSpec{
					Placement: rlarkiov1alpha1.TaskPlacementSpec{
						NodeSelector: map[string]string{"gpu": "true"},
					},
				},
			}},
		},
	}
}

// TestValidateTenantJobSchedulingDomainRefused covers the Domain branch: a
// Domain the caller cannot schedule answers 403 with the operation it lacks.
func TestValidateTenantJobSchedulingDomainRefused(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedMembership(f, "alice", testTenantA, tenant.RoleMember)
	g := newTenancyGateway(f)
	g.kubeClient = clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d1"}},
	)
	c, w := newSchedulingContext("alice", "user")

	require.False(t, g.validateTenantJobScheduling(c, jobSelectingNodeWithNoTasks("d1")))
	require.Equal(t, http.StatusForbidden, w.Code)
	resp := decodeError(t, w)
	require.Equal(t, CodeForbidden, resp.Code)
	require.Equal(t, "Domain", resp.Details["resource"])
	require.Equal(t, "d1", resp.Details["name"])
	require.Equal(t, tenant.BindingOperationSchedule, resp.Details["requiredOperation"])
}

// jobSelectingNodeWithNoTasks keeps the Domain check isolated from the Node
// selector check so the two refusals are asserted separately.
func jobSelectingNodeWithNoTasks(domain string) *rlarkiov1alpha1.Job {
	return &rlarkiov1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j1", Labels: map[string]string{coretenant.IDLabel: testTenantA}},
		Spec:       rlarkiov1alpha1.JobSpec{Domain: domain},
	}
}

func TestValidateTenantJobSchedulingDomainMissingIsRefused(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedMembership(f, "alice", testTenantA, tenant.RoleMember)
	g := newTenancyGateway(f)
	g.kubeClient = clientset.NewSimpleClientset()
	c, w := newSchedulingContext("alice", "user")

	require.False(t, g.validateTenantJobScheduling(c, jobSelectingNodeWithNoTasks("absent")))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, "Domain", decodeError(t, w).Details["resource"])
}

// TestValidateTenantJobSchedulingNodeAllocation is the table covering how a
// usage binding on a Node gates scheduling: a missing, expired, or use-only
// allocation is refused, while an unexpired schedule allocation is accepted.
func TestValidateTenantJobSchedulingNodeAllocation(t *testing.T) {
	past := time.Now().Add(-time.Minute)
	future := time.Now().Add(time.Hour)

	cases := []struct {
		name    string
		binding *tenant.UsageBinding
		allowed bool
	}{
		{
			name:    "no allocation",
			binding: nil,
			allowed: false,
		},
		{
			name: "expired allocation",
			binding: &tenant.UsageBinding{
				ID: "ub-1", ResourceKind: "Node", ResourceName: "n1", TenantID: testTenantA,
				BindingType:       tenant.BindingTypeShared,
				AllowedOperations: []string{tenant.BindingOperationSchedule}, ExpiresAt: &past,
			},
			allowed: false,
		},
		{
			name: "use only",
			binding: &tenant.UsageBinding{
				ID: "ub-1", ResourceKind: "Node", ResourceName: "n1", TenantID: testTenantA,
				BindingType:       tenant.BindingTypeShared,
				AllowedOperations: []string{tenant.BindingOperationUse},
			},
			allowed: false,
		},
		{
			name: "schedulable",
			binding: &tenant.UsageBinding{
				ID: "ub-1", ResourceKind: "Node", ResourceName: "n1", TenantID: testTenantA,
				BindingType:       tenant.BindingTypeShared,
				AllowedOperations: []string{tenant.BindingOperationUse, tenant.BindingOperationSchedule},
				ExpiresAt:         &future,
			},
			allowed: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeTenancyStores()
			seedActiveTenant(f, testTenantA)
			seedMembership(f, "alice", testTenantA, tenant.RoleMember)
			if tc.binding != nil {
				addBinding(f, *tc.binding)
			}
			g := newTenancyGateway(f)
			g.kubeClient = clientset.NewSimpleClientset(
				nodeWithLabels("n1", map[string]string{"gpu": "true"}),
			)
			c, w := newSchedulingContext("alice", "user")

			require.Equal(t, tc.allowed, g.validateTenantJobScheduling(c, jobSelectingNode("")))
			if tc.allowed {
				require.Equal(t, http.StatusOK, w.Code, "an allowed Job must not write a refusal")
				require.Empty(t, w.Body.String())
				return
			}
			require.Equal(t, http.StatusForbidden, w.Code)
			resp := decodeError(t, w)
			require.Equal(t, "Node selector", resp.Details["resource"])
			require.Equal(t, "{gpu=true}", resp.Details["name"])
			require.Equal(t, tenant.BindingOperationSchedule, resp.Details["requiredOperation"])
		})
	}
}

func TestValidateTenantJobSchedulingRejectsUnmatchedSelector(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	seedMembership(f, "alice", testTenantA, tenant.RoleMember)
	g := newTenancyGateway(f)
	g.kubeClient = clientset.NewSimpleClientset(
		nodeWithLabels("n1", map[string]string{"gpu": "false"}),
	)
	c, w := newSchedulingContext("alice", "user")

	require.False(t, g.validateTenantJobScheduling(c, jobSelectingNode("")))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, "{gpu=true}", decodeError(t, w).Details["name"])
}

func TestValidateTenantJobSchedulingRequiresAllocationForAdmin(t *testing.T) {
	f := newFakeTenancyStores()
	g := newTenancyGateway(f)
	g.kubeClient = clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d1"}},
		nodeWithLabels("n1", map[string]string{"gpu": "true"}),
	)
	c, w := newSchedulingContext("admin-1", roleAdmin)

	require.False(t, g.validateTenantJobScheduling(c, jobSelectingNode("d1")))
	require.Equal(t, http.StatusForbidden, w.Code)
}

// TestValidateTenantJobSchedulingWithoutTenancy proves the allocator is inert
// without a configured tenancy store, preserving the legacy single-tenant path.
func TestValidateTenantJobSchedulingWithoutTenancy(t *testing.T) {
	g := &Gateway{tenants: coretenant.StaticProvider{}}
	c, _ := newSchedulingContext("alice", "user")

	require.True(t, g.validateTenantJobScheduling(c, jobSelectingNode("d1")))
}

func TestStartPlacementOfStoredBusinessJobAcceptsLiveScheduleGrant(t *testing.T) {
	stores := newFakeTenancyStores()
	g := newTenancyGateway(stores)
	node := placementNode("gpu-a", map[string]string{"kubernetes.io/hostname": "gpu-a"})
	node.Status.Conditions = []metav1.Condition{{Type: rlarkiov1alpha1.ConditionTypeSchedulable, Status: metav1.ConditionTrue}}
	cluster := &rlarkiov1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-a"}, Status: rlarkiov1alpha1.ClusterStatus{Phase: rlarkiov1alpha1.ClusterOnline}}
	g.kubeClient = clientset.NewSimpleClientset(node, cluster)
	job := placementJob(map[string]string{"kubernetes.io/hostname": "gpu-a"}, nil)
	coretenant.SetIdentity(job, testTenantA, "creator", "alice")
	grants, admissionErr := g.checkTenantJobScheduling(t.Context(), job)
	require.NotNil(t, admissionErr)
	require.Empty(t, grants)
	addBinding(stores, tenant.UsageBinding{TenantID: testTenantA, ResourceKind: "Node", ResourceName: node.Name, AllowedOperations: []string{tenant.BindingOperationSchedule}})
	grants, admissionErr = g.checkTenantJobScheduling(t.Context(), job)
	require.Nil(t, admissionErr)
	require.NoError(t, g.validateJobPlacement(t.Context(), job, grants, languageEnglish))
}

func TestNodeReleaseRetainsBindingWhileWorkerRuns(t *testing.T) {
	f := newFakeTenancyStores()
	seedActiveTenant(f, testTenantA)
	g := newTenancyGateway(f)
	g.kubeClient = clientset.NewSimpleClientset(&rlarkiov1alpha1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "cluster"}, Status: rlarkiov1alpha1.PodStatus{Node: "node-a", Phase: rlarkiov1alpha1.PodPhaseRunning}})
	r := newUsageBindingTestRouter(g, "admin-1", roleAdmin)
	path := "/api/v1/tenants/" + testTenantA + "/usage-bindings"
	created := doJSONWithHeaders(t, r, http.MethodPost, path, map[string]any{"resourceKind": "Node", "resourceName": "node-a"}, nil)
	require.Equal(t, http.StatusCreated, created.Code)
	var binding tenant.UsageBinding
	decodeBody(t, created, &binding)
	for lang, want := range map[string]string{"zh": "等节点空闲后再回收", "en": "retry once the node is free"} {
		deleted := doJSONWithHeaders(t, r, http.MethodDelete, path+"/"+binding.ID, nil, map[string]string{"Accept-Language": lang})
		require.Equal(t, http.StatusConflict, deleted.Code)
		resp := decodeError(t, deleted)
		require.Equal(t, CodeConflict, resp.Code)
		require.Equal(t, "node_in_use", resp.Details["reason"])
		require.Equal(t, "node-a", resp.Details["node"])
		require.Contains(t, resp.Message, want)
		require.Len(t, f.bindings, 1)
	}

	require.NoError(t, g.kubeClient.RlinfV1alpha1().Pods("cluster").Delete(t.Context(), "worker", metav1.DeleteOptions{}))
	retry := doJSONWithHeaders(t, r, http.MethodDelete, path+"/"+binding.ID, nil, nil)
	require.Equal(t, http.StatusNoContent, retry.Code)
	require.Empty(t, f.bindings)
}

func TestReleaseWaitsForPendingTaskBeforePodObservation(t *testing.T) {
	template := &corev1.PodTemplateSpec{}
	template.Spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchFields: []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{"bound"}}}}}}}}
	task := &rlarkiov1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "agent"}}
	task.Spec.Workload.Template = template
	g := &Gateway{kubeClient: clientset.NewSimpleClientset(task)}
	require.ErrorIs(t, g.checkNodeRelease(context.Background(), "bound"), errNodeInUse)
	require.NoError(t, g.checkNodeRelease(context.Background(), "other"))
}

func TestTenantSeesOwnDefaultAndBusinessDomains(t *testing.T) {
	const business = "dm-abcdef1234567890"
	const foreign = "dm-9999999999999999"
	ownDefault := "dm-default-" + testTenantA
	domain := func(id, owner string) *rlarkiov1alpha1.Domain {
		return &rlarkiov1alpha1.Domain{
			ObjectMeta: metav1.ObjectMeta{Name: id, Labels: map[string]string{coretenant.IDLabel: owner}},
			Spec:       rlarkiov1alpha1.DomainSpec{ID: id},
		}
	}
	stores := newFakeTenancyStores()
	seedActiveTenant(stores, testTenantA)
	seedMembership(stores, "alice", testTenantA, tenant.RoleMember)
	g := newTenancyGateway(stores)
	g.kubeClient = clientset.NewSimpleClientset(domain("default", "default"), domain(ownDefault, testTenantA), domain(business, testTenantA), domain(foreign, testTenantB))
	g.accessors = registerAccessors(g.kubeClient)
	c, w := newSchedulingContext("alice", "user")
	g.handleListKube(c, "domains")
	require.Equal(t, http.StatusOK, w.Code)
	var list rlarkiov1alpha1.DomainList
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	var ids []string
	for _, d := range list.Items {
		ids = append(ids, d.Spec.ID)
	}
	require.ElementsMatch(t, []string{ownDefault, business}, ids)
	for _, id := range []string{foreign, "dm-0000000000000000"} {
		c, w = newSchedulingContext("alice", "user")
		job := jobSelectingNodeWithNoTasks("")
		job.Spec.DomainID = id
		require.False(t, g.resolveJobDomainForCreate(c, job))
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Equal(t, "unknown domain reference", decodeError(t, w).Message)
	}
}

func TestTenantJobEditDomain(t *testing.T) {
	const defaultID = "dm-default-" + testTenantA
	const customID = "dm-0123456789abcdef"
	for _, tc := range []struct {
		name, stored, requested, want                   string
		archived, replace, noDefault, missing, mismatch bool
		pool                                            bool
	}{
		{name: "edit and restart", stored: defaultID, want: defaultID},
		{name: "recover missing domain", want: defaultID},
		{name: "preserve custom network", stored: customID, want: customID},
		{name: "explicit selection", stored: defaultID, requested: customID, want: customID},
		{name: "archived edit", stored: customID, want: customID, archived: true},
		{name: "archived recovery", want: defaultID, archived: true},
		{name: "full replacement", stored: customID, replace: true},
		{name: "tenant without a default", noDefault: true},
		{name: "pending network prevents restoration", noDefault: true, archived: true, pool: true},
		{name: "pending network prevents edit", noDefault: true, pool: true},
		{name: "pending network preserves existing domain", stored: customID, noDefault: true, pool: true, want: customID},
		{name: "unavailable domain", missing: true},
		{name: "wrong domain identity", mismatch: true},
		{name: "unavailable archived domain", missing: true, archived: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stores := newFakeTenancyStores()
			seedActiveTenant(stores, testTenantA)
			seedMembership(stores, "user", testTenantA, tenant.RoleMember)
			if !tc.noDefault {
				owner := stores.tenants[testTenantA]
				owner.Settings = map[string]any{"defaultDomain": defaultID}
				stores.tenants[testTenantA] = owner
			}
			g := newTenancyGateway(stores)
			g.config.SyncResources = []string{"jobs"}
			if tc.pool {
				g.config.TenantDomainPoolCIDR = "10.241.0.0/16"
			}
			labels := map[string]string{coretenant.IDLabel: testTenantA}
			client := clientset.NewSimpleClientset(&rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "cluster", Labels: labels}})
			addBinding(stores, tenant.UsageBinding{
				TenantID: testTenantA, ResourceKind: "Node", ResourceName: "worker",
				AllowedOperations: []string{tenant.BindingOperationSchedule},
			})
			for _, id := range []string{customID, defaultID} {
				if !tc.missing {
					actualID := id
					if tc.mismatch {
						actualID = "dm-eeeeeeeeeeeeeeee"
					}
					require.NoError(t, client.Tracker().Add(&rlarkiov1alpha1.Domain{ObjectMeta: metav1.ObjectMeta{Name: id, Labels: labels}, Spec: rlarkiov1alpha1.DomainSpec{ID: actualID}}))
				}
			}
			saved := jobSelectingNodeWithNoTasks(tc.stored)
			saved.Spec.DomainID = tc.stored
			saved.Spec.Suspended = true
			saved.UID = "original"
			saved.Annotations = map[string]string{coretenant.CreatedByAnnotation: "user"}
			saved.Spec.Tasks = []rlarkiov1alpha1.JobTaskTemplate{{Name: "old"}}
			raw, err := json.Marshal(saved)
			require.NoError(t, err)
			archive := &fakeArchive{client: client, object: raw}
			if !tc.archived {
				require.NoError(t, client.Tracker().Add(saved))
			}
			g.kubeClient, g.accessors, g.archiveClient = client, registerAccessors(client), archive
			w, c := newArchiveContext(`{"spec":{"domainId":"` + tc.requested + `","tasks":[{"name":"actor","workload":{"kind":"rlinf.io/ray"}},{"name":"env","workload":{"kind":"rlinf.io/ray"}}]}}`)
			c.Request.Method = http.MethodPut
			c.Request.Header.Set(tenantHeader, testTenantA)
			if !tc.replace {
				c.Request.URL.RawQuery = "mergeMetadata=true"
			}
			c.Params = gin.Params{{Key: "name", Value: saved.Name}}
			g.handleKubeUpdate("jobs")(c)
			pending := tc.pool && tc.noDefault && tc.stored == ""
			if tc.missing || tc.mismatch || pending {
				if pending {
					require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
					require.Equal(t, "tenant_domain_not_ready", decodeError(t, w).Details["reason"])
				} else {
					require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
				}
				require.Zero(t, archive.submitted)
				for _, action := range client.Actions() {
					require.NotEqual(t, "update", action.GetVerb())
				}
				return
			}
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			job, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), saved.Name, metav1.GetOptions{})
			require.NoError(t, err)
			require.False(t, job.Spec.Suspended)
			require.Len(t, job.Spec.Tasks, 2)
			require.Equal(t, tc.want, job.Spec.Domain)
			require.Equal(t, tc.want, job.Spec.DomainID)
			if tc.archived {
				require.NotNil(t, archive.restoreRequest.ReplacementSpec)
				require.Equal(t, tc.want, archive.restoreRequest.ReplacementSpec.Domain)
				require.Equal(t, tc.want, archive.restoreRequest.ReplacementSpec.DomainID)
			}
		})
	}
}

func TestTenantJobSchedulingUsesEffectiveDomainID(t *testing.T) {
	const owned = "dm-0123456789abcdef"
	const other = "dm-1111111111111111"
	stores := newFakeTenancyStores()
	seedActiveTenant(stores, testTenantA)
	g := newTenancyGateway(stores)
	g.kubeClient = clientset.NewSimpleClientset(
		&rlarkiov1alpha1.Domain{ObjectMeta: metav1.ObjectMeta{Name: owned, Labels: map[string]string{coretenant.IDLabel: testTenantA}}, Spec: rlarkiov1alpha1.DomainSpec{ID: owned}},
		&rlarkiov1alpha1.Domain{ObjectMeta: metav1.ObjectMeta{Name: other, Labels: map[string]string{coretenant.IDLabel: testTenantB}}, Spec: rlarkiov1alpha1.DomainSpec{ID: other}},
	)
	job := jobSelectingNodeWithNoTasks("")
	job.Spec.DomainID = other
	_, denied := g.checkTenantJobScheduling(t.Context(), job)
	require.NotNil(t, denied)
	require.Equal(t, http.StatusForbidden, denied.status)
	job.Spec.DomainID = owned
	job.Spec.Domain = other
	_, denied = g.checkTenantJobScheduling(t.Context(), job)
	require.NotNil(t, denied)
	job.Spec.Domain = ""
	_, denied = g.checkTenantJobScheduling(t.Context(), job)
	require.Nil(t, denied)
}

func TestFirstTenantRayJobNetwork(t *testing.T) {
	t.Run("new business tenant owner", func(t *testing.T) { testFirstTenantRayJob(t, false) })
	t.Run("default tenant user", func(t *testing.T) { testFirstTenantRayJob(t, true) })
}

func testFirstTenantRayJob(t *testing.T, platform bool) {
	stores := newFakeTenancyStores()
	stores.users["owner"] = tenant.User{ID: "owner", Username: "owner", PlatformRole: "user", Status: tenant.UserStatusActive}
	var workspace *tenant.Tenant
	defaultID := "dm-default-" + coretenant.DefaultID
	if platform {
		seedActiveTenant(stores, coretenant.DefaultID)
		seedMembership(stores, "owner", coretenant.DefaultID, tenant.RoleMember)
		workspace = &tenant.Tenant{ID: coretenant.DefaultID, Status: tenant.StatusActive}
	} else {
		var err error
		workspace, err = stores.CreateTenant(t.Context(), tenant.Tenant{DisplayName: "training"}, "owner")
		require.NoError(t, err)
		defaultID = "dm-default-" + workspace.ID
	}
	g := newTenancyGateway(stores)
	g.config.TenantMVP = true
	g.config.TenantDomainPoolCIDR = "10.241.0.0/16"
	g.config.SyncResources = []string{"jobs"}
	client := clientset.NewSimpleClientset()
	g.kubeClient, g.accessors = client, registerAccessors(client)
	for _, region := range []string{"a", "b"} {
		node := placementNode("gpu-"+region, map[string]string{"kubernetes.io/hostname": "gpu-" + region})
		node.Namespace = "agent-" + region
		node.Status.Conditions = []metav1.Condition{{Type: rlarkiov1alpha1.ConditionTypeSchedulable, Status: metav1.ConditionTrue}}
		cluster := &rlarkiov1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster-" + region},
			Spec:       rlarkiov1alpha1.ClusterSpec{AgentNamespace: node.Namespace},
			Status:     rlarkiov1alpha1.ClusterStatus{Phase: rlarkiov1alpha1.ClusterOnline},
		}
		require.NoError(t, client.Tracker().Add(cluster))
		require.NoError(t, client.Tracker().Add(node))
		addBinding(stores, tenant.UsageBinding{TenantID: workspace.ID, ResourceKind: "Node", ResourceName: node.Name, AllowedOperations: []string{tenant.BindingOperationSchedule}})
	}
	const body = `{"metadata":{"name":"first-ray"},"spec":{"tasks":[
		{"name":"actor","workload":{"kind":"rlinf.io/ray"},"placement":{"nodeSelector":{"kubernetes.io/hostname":"gpu-a"}}},
		{"name":"env","workload":{"kind":"rlinf.io/ray"},"placement":{"nodeSelector":{"kubernetes.io/hostname":"gpu-b"}}}
	]}}`
	create := func(body string) *httptest.ResponseRecorder {
		c, w := newSchedulingContext("owner", "user")
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/rlinf.io/v1alpha1/jobs", strings.NewReader(body))
		c.Set(authTenantKey, workspace.ID)
		c.Request.Header.Set(tenantHeader, workspace.ID)
		g.handleKubeCreate("jobs")(c)
		return w
	}
	assertPending := func(t *testing.T) {
		t.Helper()
		w := create(body)
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		list, err := client.RlinfV1alpha1().Jobs().List(t.Context(), metav1.ListOptions{})
		require.NoError(t, err)
		require.Empty(t, list.Items)
		require.Equal(t, "tenant_domain_not_ready", decodeError(t, w).Details["reason"])
	}
	// A ready platform Domain cannot substitute for a tenant-owned network.
	require.NoError(t, client.Tracker().Add(&rlarkiov1alpha1.Domain{ObjectMeta: metav1.ObjectMeta{Name: "default", Labels: map[string]string{coretenant.IDLabel: "default"}}, Spec: rlarkiov1alpha1.DomainSpec{ID: "default"}}))
	t.Run("before provisioning", assertPending)
	workspace.Settings = tenant.Settings{"defaultDomain": defaultID}
	workspace.Conditions = []metav1.Condition{{Type: "DefaultDomainReady", Status: metav1.ConditionFalse}}
	stores.tenants[workspace.ID] = *workspace
	t.Run("stale setting after provisioning failure", assertPending)
	workspace.Conditions[0].Status = metav1.ConditionTrue
	stores.tenants[workspace.ID] = *workspace
	t.Run("domain disappeared", assertPending)
	domain := &rlarkiov1alpha1.Domain{ObjectMeta: metav1.ObjectMeta{Name: defaultID, Labels: map[string]string{coretenant.IDLabel: testTenantB}}, Spec: rlarkiov1alpha1.DomainSpec{ID: defaultID}}
	require.NoError(t, client.Tracker().Add(domain))
	t.Run("wrong owner", assertPending)
	domain.Labels[coretenant.IDLabel] = workspace.ID
	_, err := client.RlinfV1alpha1().Domains().Update(t.Context(), domain, metav1.UpdateOptions{})
	require.NoError(t, err)
	// Both a fresh console draft and a copy omit network references. The
	// copy must receive its own tenant's network even for a single role.
	for _, tc := range []struct{ name, refs string }{
		{"single", ""},
		{"single-copy", `"domainId":"","domain":"",`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := create(`{"metadata":{"name":"` + tc.name + `"},"spec":{` + tc.refs + `"tasks":[
				{"name":"actor","workload":{"kind":"rlinf.io/ray"},"placement":{"nodeSelector":{"kubernetes.io/hostname":"gpu-a"}}}
			]}}`)
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			var created rlarkiov1alpha1.Job
			decodeBody(t, w, &created)
			saved, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), created.Name, metav1.GetOptions{})
			require.NoError(t, err)
			require.Equal(t, workspace.ID, saved.Labels[coretenant.IDLabel])
			require.Equal(t, defaultID, saved.Spec.DomainID)
			require.Equal(t, defaultID, saved.Spec.Domain)
			require.Len(t, saved.Spec.Tasks, 1)
		})
	}
	w := create(body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created rlarkiov1alpha1.Job
	decodeBody(t, w, &created)
	saved, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), created.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, workspace.ID, coretenant.IDOf(saved))
	require.Equal(t, defaultID, saved.Spec.DomainID)
	require.Equal(t, defaultID, saved.Spec.Domain)
	require.Len(t, saved.Spec.Tasks, 2)
	c, w := newSchedulingContext("owner", "user")
	c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/rlinf.io/v1alpha1/jobs/"+saved.Name+"?mergeMetadata=true", strings.NewReader(strings.Replace(body, "first-ray", saved.Name, 1)))
	c.Set(authTenantKey, workspace.ID)
	c.Request.Header.Set(tenantHeader, workspace.ID)
	c.Params = gin.Params{{Key: "name", Value: saved.Name}}
	g.handleKubeUpdate("jobs")(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	edited, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), saved.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, defaultID, edited.Spec.Domain)
	require.Equal(t, defaultID, edited.Spec.DomainID)
}

func TestDefaultTenantNetworkCompatibility(t *testing.T) {
	stores := newFakeTenancyStores()
	seedActiveTenant(stores, coretenant.DefaultID)
	g := newTenancyGateway(stores)
	g.config.TenantDomainPoolCIDR = "10.241.0.0/16"
	ray := rlarkiov1alpha1.JobTaskTemplate{TaskSpec: rlarkiov1alpha1.TaskSpec{Workload: rlarkiov1alpha1.TaskWorkloadSpec{Kind: "rlinf.io/ray"}}}
	job := &rlarkiov1alpha1.Job{Spec: rlarkiov1alpha1.JobSpec{Tasks: []rlarkiov1alpha1.JobTaskTemplate{ray, ray}}}
	// Unlabelled historical Jobs do not implicitly enter a network.
	id, pending := g.tenantDefaultDomain(t.Context(), job, &job.Spec)
	require.Nil(t, pending)
	require.Empty(t, id)

	coretenant.SetIdentity(job, coretenant.DefaultID, "owner", "owner")
	g.config.TenantDomainPoolCIDR = ""
	id, pending = g.tenantDefaultDomain(t.Context(), job, &job.Spec)
	require.Nil(t, pending)
	require.Empty(t, id)

	g.config.TenantDomainPoolCIDR = "10.241.0.0/16"
	job.Spec.Tasks[1].Workload.Kind = "example.org/other"
	id, pending = g.tenantDefaultDomain(t.Context(), job, &job.Spec)
	require.Nil(t, pending)
	require.Empty(t, id)

	job.Spec.Tasks = job.Spec.Tasks[:1]
	id, pending = g.tenantDefaultDomain(t.Context(), job, &job.Spec)
	require.Nil(t, pending)
	require.Empty(t, id)
}

func TestSingleRoleTenantNetworkReadiness(t *testing.T) {
	const id = "dm-default-default"
	stores := newFakeTenancyStores()
	seedActiveTenant(stores, coretenant.DefaultID)
	workspace := stores.tenants[coretenant.DefaultID]
	workspace.Settings = tenant.Settings{"defaultDomain": id}
	workspace.Conditions = []metav1.Condition{{Type: "DefaultDomainReady", Status: metav1.ConditionTrue}}
	stores.tenants[coretenant.DefaultID] = workspace

	g := newTenancyGateway(stores)
	g.config.TenantDomainPoolCIDR = "10.241.0.0/16"
	domain := &rlarkiov1alpha1.Domain{
		ObjectMeta: metav1.ObjectMeta{Name: id, Labels: map[string]string{coretenant.IDLabel: coretenant.DefaultID}},
		Spec:       rlarkiov1alpha1.DomainSpec{ID: id},
	}
	g.kubeClient = clientset.NewSimpleClientset(domain)
	job := &rlarkiov1alpha1.Job{Spec: rlarkiov1alpha1.JobSpec{Tasks: []rlarkiov1alpha1.JobTaskTemplate{{Name: "actor"}}}}
	check := func(want string) {
		t.Helper()
		spec := job.Spec
		require.NoError(t, g.resolveEditedJobDomain(t.Context(), job, &spec))
		require.Equal(t, want, spec.DomainID)
		require.Equal(t, want, spec.Domain)
	}
	check("") // A legacy Job with no tenant label must not be adopted.
	coretenant.SetIdentity(job, coretenant.DefaultID, "owner", "owner")
	check(id)
	workspace.Conditions[0].Status = metav1.ConditionFalse
	stores.tenants[coretenant.DefaultID] = workspace
	check("") // The saved setting alone does not imply readiness.
	workspace.Conditions[0].Status = metav1.ConditionTrue
	stores.tenants[coretenant.DefaultID] = workspace
	domain.Labels[coretenant.IDLabel] = testTenantA
	g.kubeClient = clientset.NewSimpleClientset(domain)
	check("")
	g.kubeClient = clientset.NewSimpleClientset()
	check("")
	domain.Labels[coretenant.IDLabel] = coretenant.DefaultID
	g.kubeClient = clientset.NewSimpleClientset(domain)
	check(id)
	g.config.TenantDomainPoolCIDR = ""
	check("")
}
