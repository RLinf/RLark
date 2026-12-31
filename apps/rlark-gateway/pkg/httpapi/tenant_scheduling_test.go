package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func TestTenantSchedulingAdmissionRoutes(t *testing.T) {
	const owner = "te-aaaaaaaaaaaaaaaa"
	const other = "te-bbbbbbbbbbbbbbbb"
	const jobSpec = `{"spec":{"domain":"shared","suspended":true}}`
	const flowSpec = `{"spec":{"jobTemplates":[{"name":"child","spec":{"domain":"shared","suspended":true}}]}}`
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/jobs", jobSpec},
		{"PUT", "/jobs/example", jobSpec},
		{"PATCH", "/jobs/example", `{"spec":{"suspended":false}}`},
		{"POST", "/jobs/example/start", ""},
		{"POST", "/workflows", flowSpec},
		{"PUT", "/workflows/example", flowSpec},
		{"PATCH", "/workflows/example", `{"spec":{"suspended":false}}`},
		{"POST", "/tasks?namespace=agent", "{}"},
		{"PUT", "/tasks/example?namespace=agent", "{}"},
		{"PATCH", "/tasks/example?namespace=agent", `{"spec":{"suspended":false}}`},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			f := newFakeTenancyStores()
			for _, id := range []string{owner, other} {
				seedTenant(f, id, tenant.StatusActive, time.Now())
				seedMembership(f, "member", id, tenant.RoleMember)
			}
			f.users["member"] = tenant.User{ID: "member", Username: "member", Status: tenant.UserStatusActive, PlatformRole: "user"}
			f.bindings = []tenant.UsageBinding{{TenantID: other, ResourceKind: "Domain", ResourceName: "shared", AllowedOperations: []string{tenant.BindingOperationSchedule}}}
			g := newTenancyGateway(f)
			obj := metav1.ObjectMeta{Name: "example", UID: "uid", ResourceVersion: "1", Labels: map[string]string{coretenant.IDLabel: owner}}
			job := &api.Job{ObjectMeta: obj, Spec: api.JobSpec{Domain: "shared", Suspended: true}}
			flow := &api.Workflow{ObjectMeta: obj, Spec: api.WorkflowSpec{Suspended: true, JobTemplates: []api.WorkflowJobTemplate{{Name: "child", Spec: job.Spec}}}}
			domain := &api.Domain{ObjectMeta: metav1.ObjectMeta{Name: "shared", Labels: map[string]string{coretenant.IDLabel: other}}}
			client := clientset.NewSimpleClientset(job, flow, domain)
			g.kubeClient, g.accessors = client, registerAccessors(client)
			g.jwtSigningKey = []byte("01234567890123456789012345678901")
			r := gin.New()
			g.RegisterRoutes(r)
			token, _, err := g.issueJWT("member", "member", "user")
			require.NoError(t, err)
			req := httptest.NewRequest(tc.method, "/api/v1/rlinf.io/v1alpha1"+tc.path, bytes.NewBufferString(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set(tenantHeader, owner)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			for _, action := range client.Actions() {
				require.Contains(t, []string{"get", "list"}, action.GetVerb(), "rejected placement mutated a resource")
			}
		})
	}
}

func TestTenantSchedulingChecksCurrentAllocation(t *testing.T) {
	const owner = "te-aaaaaaaaaaaaaaaa"
	const other = "te-bbbbbbbbbbbbbbbb"
	f := newFakeTenancyStores()
	g := newTenancyGateway(f)
	g.kubeClient = clientset.NewSimpleClientset(
		&api.Node{ObjectMeta: metav1.ObjectMeta{Name: "foreign", Namespace: "cluster", Labels: map[string]string{coretenant.IDLabel: other}},
			Status: api.NodeStatus{ObservedNodeLabels: map[string]string{"pool": "foreign"}}},
		&api.Domain{ObjectMeta: metav1.ObjectMeta{Name: "shared", Labels: map[string]string{coretenant.IDLabel: other}}},
	)
	job := &api.Job{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{coretenant.IDLabel: owner}}}
	check := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/jobs", nil)
		c.Set(authRoleKey, roleAdmin)
		permitted := g.validateTenantJobScheduling(c, job)
		require.Equal(t, want, w.Code, w.Body.String())
		require.Equal(t, want == http.StatusOK, permitted)
	}
	job.Spec.Domain = "shared"
	grant := tenant.UsageBinding{TenantID: owner, ResourceKind: "Domain", ResourceName: "shared", AllowedOperations: []string{tenant.BindingOperationSchedule}}
	f.bindings = []tenant.UsageBinding{grant}
	check(http.StatusOK)
	past := time.Now().Add(-time.Minute)
	f.bindings[0].ExpiresAt = &past
	check(http.StatusForbidden)
	f.bindings = nil
	check(http.StatusForbidden)
	f.setFailing(true)
	check(http.StatusServiceUnavailable)
	f.setFailing(false)
	f.bindings = []tenant.UsageBinding{grant}
	check(http.StatusOK)

	job.Spec.Domain = ""
	job.Spec.Tasks = []api.JobTaskTemplate{{Name: "worker"}}
	check(http.StatusForbidden)
	_, err := g.kubeClient.RlinfV1alpha1().Nodes("cluster").Create(t.Context(), &api.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "local", Namespace: "cluster", Labels: map[string]string{coretenant.IDLabel: owner}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	check(http.StatusForbidden)
	f.bindings = []tenant.UsageBinding{{TenantID: owner, ResourceKind: "Node", ResourceName: "local", AllowedOperations: []string{tenant.BindingOperationSchedule}}}
	check(http.StatusOK)
	job.Spec.Tasks[0].Placement.NodeSelector = map[string]string{"pool": "foreign"}
	check(http.StatusForbidden)
	grant.ResourceKind, grant.ResourceName = "Node", "foreign"
	f.bindings = []tenant.UsageBinding{grant}
	check(http.StatusOK)
	f.bindings[0].AllowedOperations = []string{tenant.BindingOperationUse}
	check(http.StatusForbidden)
}

func TestArchivedJobRestoreRequiresWorkloadTenantSchedulingGrant(t *testing.T) {
	const owner = "te-aaaaaaaaaaaaaaaa"
	const other = "te-bbbbbbbbbbbbbbbb"
	f := newFakeTenancyStores()
	seedTenant(f, owner, tenant.StatusActive, time.Now())
	seedMembership(f, "member", owner, tenant.RoleMember)
	f.users["member"] = tenant.User{ID: "member", Username: "member", Status: tenant.UserStatusActive, PlatformRole: "user"}
	g := newTenancyGateway(f)
	g.config.SyncResources = []string{"jobs"}
	client := clientset.NewSimpleClientset(
		&api.Domain{ObjectMeta: metav1.ObjectMeta{Name: "shared", Labels: map[string]string{coretenant.IDLabel: other}}},
		&api.Node{ObjectMeta: metav1.ObjectMeta{Name: "local", Namespace: "agent", Labels: map[string]string{coretenant.IDLabel: owner}}},
	)
	g.kubeClient, g.accessors = client, registerAccessors(client)
	saved := &api.Job{ObjectMeta: metav1.ObjectMeta{Name: "saved", UID: "saved-uid", Labels: map[string]string{coretenant.IDLabel: owner}},
		Spec: api.JobSpec{Domain: "shared", Tasks: []api.JobTaskTemplate{{Name: "worker"}}}}
	coretenant.SetIdentity(saved, owner, "member", "member")
	raw, err := json.Marshal(saved)
	require.NoError(t, err)
	archive := &fakeArchive{client: client, object: raw}
	g.archiveClient = archive
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	r := gin.New()
	g.RegisterRoutes(r)
	token, _, err := g.issueJWT("member", "member", "user")
	require.NoError(t, err)
	request := func(bearer, method, path, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/rlinf.io/v1alpha1/jobs/saved"+path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set(tenantHeader, owner)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, want, w.Code, w.Body.String())
	}
	request(token, http.MethodPost, "/start", `{}`, http.StatusForbidden)
	request(token, http.MethodPut, "", `{"spec":{"domain":"shared","tasks":[{"name":"worker"}]}}`, http.StatusForbidden)
	request(token, http.MethodPatch, "", `{}`, http.StatusForbidden)
	require.Zero(t, archive.submitted)
	f.bindings = []tenant.UsageBinding{{TenantID: owner, ResourceKind: "Domain", ResourceName: "shared", AllowedOperations: []string{tenant.BindingOperationSchedule}}}
	seedMembership(f, "owner", owner, tenant.RoleTenantOwner)
	ownerToken, _, err := g.issueJWT("owner", "owner", "user")
	require.NoError(t, err)
	request(ownerToken, http.MethodPost, "/start", `{}`, http.StatusForbidden)
	request(ownerToken, http.MethodPut, "", `{"spec":{"domain":"shared","tasks":[{"name":"worker"}]}}`, http.StatusForbidden)
	request(ownerToken, http.MethodPatch, "", `{}`, http.StatusForbidden)
	require.Zero(t, archive.submitted)

	request(token, http.MethodPost, "/start", `{}`, http.StatusForbidden)
	require.Zero(t, archive.submitted)
	addBinding(f, tenant.UsageBinding{TenantID: owner, ResourceKind: "Node", ResourceName: "local", AllowedOperations: []string{tenant.BindingOperationSchedule}})
	request(token, http.MethodPost, "/start", `{}`, http.StatusOK)
	require.Equal(t, 1, archive.submitted)
	require.Equal(t, "saved-uid", archive.restoreRequest.SourceUID)
	require.Equal(t, "revision", archive.restoreRequest.SourceRevision)
}

func TestDefaultJobStartRequiresCurrentNodeAllocation(t *testing.T) {
	const owner = coretenant.DefaultID
	f := newFakeTenancyStores()
	seedActiveTenant(f, owner)
	seedMembership(f, "u-user", owner, tenant.RoleMember)
	f.users["u-user"] = tenant.User{ID: "u-user", Username: "user", Status: tenant.UserStatusActive, PlatformRole: "user"}
	g := newTenancyGateway(f)
	labels := map[string]string{"kubernetes.io/hostname": "gpu20"}
	node := placementNode("gpu20", labels)
	node.Status.Conditions = []metav1.Condition{{Type: api.ConditionTypeSchedulable, Status: metav1.ConditionTrue}}
	cluster := &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "compute"}, Spec: api.ClusterSpec{AgentNamespace: node.Namespace}, Status: api.ClusterStatus{Phase: api.ClusterOnline}}
	job := placementJob(labels, nil)
	job.UID, job.ResourceVersion, job.Spec.Suspended = "job-id", "1", true
	coretenant.SetIdentity(job, owner, "u-user", "user")
	client := clientset.NewSimpleClientset(job, node, cluster)
	g.kubeClient, g.accessors = client, registerAccessors(client)
	g.jwtSigningKey = []byte("01234567890123456789012345678901")
	r := gin.New()
	g.RegisterRoutes(r)
	token, _, err := g.issueJWT("u-user", "user", "user")
	require.NoError(t, err)
	path := workloadAPIPrefix + "/jobs/" + job.Name
	headers := map[string]string{"Authorization": "Bearer " + token, tenantHeader: owner}
	start := func(want int) {
		t.Helper()
		w := doJSONWithHeaders(t, r, http.MethodPost, path+"/start", nil, headers)
		require.Equal(t, want, w.Code, w.Body.String())
	}
	start(http.StatusForbidden)
	restart := doJSONWithHeaders(t, r, http.MethodPatch, path, map[string]any{"metadata": map[string]any{"annotations": map[string]string{"rlark.io/restarted-at": "2026-01-01T01:00:00Z"}}, "spec": map[string]bool{"suspended": false}}, headers)
	require.Equal(t, http.StatusForbidden, restart.Code, restart.Body.String())
	grant := tenant.UsageBinding{ResourceKind: "Node", ResourceName: node.Name, TenantID: owner, BindingType: tenant.BindingTypeShared, AllowedOperations: []string{tenant.BindingOperationSchedule}}
	other := grant
	other.TenantID, other.BindingType = testTenantB, tenant.BindingTypeExclusive
	f.bindings = []tenant.UsageBinding{other}
	start(http.StatusForbidden)
	f.bindings = append(f.bindings, grant)
	start(http.StatusForbidden)
	for _, a := range client.Actions() {
		require.Contains(t, []string{"get", "list"}, a.GetVerb())
	}
	f.bindings = []tenant.UsageBinding{grant}
	start(http.StatusOK)
	f.bindings = nil
	stop := doJSONWithHeaders(t, r, http.MethodPatch, path, map[string]any{"spec": map[string]bool{"suspended": true}}, headers)
	require.Equal(t, http.StatusOK, stop.Code, stop.Body.String())
	start(http.StatusForbidden)
}
