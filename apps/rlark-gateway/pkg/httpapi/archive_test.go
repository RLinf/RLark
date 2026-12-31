package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/coreclient"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	corearchive "github.com/rlinf/rlark/apps/rlark/pkg/archive"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clienttesting "k8s.io/client-go/testing"
)

type fakeArchive struct {
	err            error
	scope          archiveapi.Scope
	restoreRequest archiveapi.RestoreRequest
	deleteRequest  archiveapi.DeleteJobRequest
	deleteErr      error
	revision       string
	submitted      int
	calls          int
	client         *fake.Clientset
	restoreErr     error
	object         json.RawMessage
}

func (f *fakeArchive) DeleteJobSnapshot(_ context.Context, req archiveapi.DeleteJobRequest, _ string) error {
	f.deleteRequest = req
	if f.revision != "" && f.revision != req.SourceRevision {
		return &coreclient.Error{Status: http.StatusConflict}
	}
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.object = nil
	return nil
}

func (f *fakeArchive) RestoreJob(ctx context.Context, req archiveapi.RestoreRequest, name string) (*api.Job, error) {
	f.restoreRequest = req
	f.scope = req.Scope
	f.calls++
	f.submitted++
	if f.restoreErr != nil {
		return nil, f.restoreErr
	}
	if f.client != nil && f.err == nil {
		var saved api.Job
		if err := json.Unmarshal(f.object, &saved); err != nil {
			return nil, err
		}
		if req.ReplacementSpec != nil {
			saved.Spec = *req.ReplacementSpec.DeepCopy()
		}
		saved.Spec.Suspended = true
		return corearchive.NewJobClient(f.client).Create(ctx, &api.Job{
			ObjectMeta: metav1.ObjectMeta{Name: name, UID: "new", ResourceVersion: "10", Labels: map[string]string{coretenant.IDLabel: coretenant.IDOf(&saved)}, Annotations: saved.GetAnnotations()},
			Spec:       saved.Spec,
		})
	}
	return &api.Job{ObjectMeta: metav1.ObjectMeta{Name: name}}, f.err
}

func newArchiveContext(body string) (*httptest.ResponseRecorder, *gin.Context) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/query", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(authSubjectKey, "user")
	return w, c
}
func (f *fakeArchive) List(_ context.Context, q archiveapi.Query) (*archiveapi.Page, error) {
	f.scope = q.Scope
	f.calls++
	page := &archiveapi.Page{Items: []archiveapi.Snapshot{}, Limit: q.Options.Limit}
	if f.object != nil {
		page.Items = append(page.Items, archiveapi.Snapshot{Object: f.object})
		page.Total = 1
	}
	return page, f.err
}
func (f *fakeArchive) Get(_ context.Context, q archiveapi.Lookup) (*archiveapi.Snapshot, error) {
	f.scope = q.Scope
	f.calls++
	var saved api.Job
	if len(f.object) != 0 {
		if err := json.Unmarshal(f.object, &saved); err != nil {
			return nil, err
		}
	}
	revision := f.revision
	if revision == "" {
		revision = "revision"
	}
	return &archiveapi.Snapshot{Ref: archiveapi.Ref{Kind: q.Ref.Kind, Name: q.Ref.Name, UID: string(saved.UID)}, Tenant: coretenant.IDOf(&saved), Revision: revision, Object: f.object}, f.err
}
func (f *fakeArchive) Tags(_ context.Context, q archiveapi.Query) ([]archiveapi.Tag, error) {
	f.scope = q.Scope
	f.calls++
	return []archiveapi.Tag{}, f.err
}
func unavailableArchive() *fakeArchive {
	return &fakeArchive{err: &coreclient.Error{Status: http.StatusNotFound}}
}

func TestDeleteArchivedJobFromTenantList(t *testing.T) {
	stores := newFakeTenancyStores()
	seedMatrixTenants(stores)
	g := newMatrixGateway(t, stores)
	g.config.SyncResources = []string{"jobs"}
	saved := &api.Job{ObjectMeta: metav1.ObjectMeta{Name: "training", UID: "archived", DeletionTimestamp: &metav1.Time{Time: time.Now()}}}
	coretenant.SetIdentity(saved, testTenantA, writeTestUserID, matrixSubjectA)
	saved.Status.Phase = api.JobPhaseStopped
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeArchive{object: raw}
	g.archiveClient = f
	router := tenantWriteTestRouter(t, g, matrixSubjectA, "user", func(r *gin.Engine) {
		r.GET("/jobs", g.handleListJobs)
		r.DELETE("/jobs/:name", g.handleKubeDelete("jobs"))
	})
	checkList := func(want int) {
		t.Helper()
		w := performJSONRequestWithTenant(t, router, http.MethodGet, "/jobs", nil, testTenantA)
		if w.Code != http.StatusOK || len(matrixListNames(t, w.Body.Bytes())) != want {
			t.Fatalf("list status %d, expected %d jobs", w.Code, want)
		}
	}
	checkList(1)
	w := performJSONRequestWithTenant(t, router, http.MethodDelete, "/jobs/training", nil, testTenantA)
	if w.Code != http.StatusOK || f.submitted != 0 {
		t.Fatalf("delete returned %d, restores %d", w.Code, f.submitted)
	}
	req := f.deleteRequest
	if req.SourceUID != "archived" || req.SourceRevision != "revision" || req.Scope.All ||
		!reflect.DeepEqual(req.Scope.Tenants, []string{testTenantA}) {
		t.Fatalf("unbound deletion: %+v", req)
	}
	checkList(0)
}

func TestJobDeletionChecksSavedAndLiveIdentity(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		creator, liveTenant               string
		replaced, failDelete, failArchive bool
		want                              int
	}{
		{name: "other creator", creator: "another", want: 403},
		{name: "other live tenant", liveTenant: testTenantB, want: 404},
		{name: "same name replacement", replaced: true, want: 409},
		{name: "management delete rejected", failDelete: true, want: 409},
		{name: "archive unavailable", failArchive: true, want: 503},
		{name: "active with finalizer update", want: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stores := newFakeTenancyStores()
			seedMatrixTenants(stores)
			saved := &api.Job{ObjectMeta: metav1.ObjectMeta{Name: "training", UID: "uid", ResourceVersion: "42"}}
			coretenant.SetIdentity(saved, testTenantA, writeTestUserID, matrixSubjectA)
			live := saved.DeepCopy()
			if tc.creator != "" {
				saved.Annotations[coretenant.CreatedByAnnotation] = tc.creator
			}
			if tc.liveTenant != "" {
				live.Labels[coretenant.IDLabel] = tc.liveTenant
			}
			if tc.replaced {
				live.UID = "new"
			}
			g := newMatrixGateway(t, stores, live)
			g.config.SyncResources = []string{"jobs"}
			raw, err := json.Marshal(saved)
			if err != nil {
				t.Fatal(err)
			}
			f := &fakeArchive{object: raw}
			if tc.failArchive {
				f.deleteErr = &coreclient.Error{Status: http.StatusServiceUnavailable}
			}
			g.archiveClient = f
			deletes := 0
			g.accessors["jobs"].delete = func(_ context.Context, _, name string, opts metav1.DeleteOptions) error {
				deletes++
				p := opts.Preconditions
				if p == nil || p.UID == nil || *p.UID != saved.UID || p.ResourceVersion == nil || *p.ResourceVersion != "42" {
					t.Fatal("unconditional live delete")
				}
				if tc.failDelete {
					return apierrors.NewConflict(api.GroupVersion.WithResource("jobs").GroupResource(), name, fmt.Errorf("changed"))
				}
				f.revision = "deleting"
				return nil
			}
			router := tenantWriteTestRouter(t, g, matrixSubjectA, "user", func(r *gin.Engine) {
				r.DELETE("/jobs/:name", g.handleKubeDelete("jobs"))
			})
			w := performJSONRequestWithTenant(t, router, http.MethodDelete, "/jobs/training", nil, testTenantA)
			if w.Code != tc.want || f.submitted != 0 || (f.object == nil) != (tc.want == 200) {
				t.Fatalf("status %d, restores %d, deleted %t", w.Code, f.submitted, f.object == nil)
			}
			if tc.want == 200 && (deletes != 1 || f.deleteRequest.SourceRevision != "deleting") {
				t.Fatal("did not recheck the finalizer update")
			}
			if tc.want != 200 && !tc.failDelete && !tc.failArchive && deletes != 0 {
				t.Fatal("unexpected live deletion")
			}
			if tc.failArchive {
				// Cleanup completed before Core recovered. Retry must delete
				// just the remaining snapshot without recreating the Job.
				f.deleteErr = nil
				g.accessors["jobs"].get = func(context.Context, string, string, metav1.GetOptions) (any, error) {
					return nil, apierrors.NewNotFound(api.GroupVersion.WithResource("jobs").GroupResource(), saved.Name)
				}
				w = performJSONRequestWithTenant(t, router, http.MethodDelete, "/jobs/training", nil, testTenantA)
				if w.Code != http.StatusOK || deletes != 1 || f.object != nil || f.submitted != 0 {
					t.Fatalf("recovery status %d, deletes %d, restores %d", w.Code, deletes, f.submitted)
				}
			}
		})
	}
}

func TestArchiveDelegationIsNotClientScope(t *testing.T) {
	f := &fakeArchive{}
	g := NewGateway(DefaultConfig())
	g.archiveClient = f
	g.users = stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"a"}}}
	w, c := newArchiveContext(`{"scope":{"all":true},"kind":"jobs","view":"latest","filters":{"limit":10}}`)
	g.handleSnapshotQuery(c)
	if w.Code != 200 || f.scope.All || len(f.scope.Tenants) != 1 || f.scope.Tenants[0] != "a" {
		t.Fatal("client scope trusted")
	}
}

func TestArchivedJobStartReturnsStartedJob(t *testing.T) {
	client := fake.NewSimpleClientset()
	f := &fakeArchive{client: client, object: json.RawMessage(`{"metadata":{"name":"saved-job","uid":"saved-uid","labels":{"rlark.io/tenant-id":"a"}}}`)}
	g := NewGateway(DefaultConfig())
	g.kubeClient, g.accessors, g.archiveClient = client, registerAccessors(client), f
	g.users = stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"a"}}}
	w, c := newArchiveContext(`{"scope":{"all":true}}`)
	c.Params = gin.Params{{Key: "name", Value: "saved-job"}}
	g.handleStartJob(c)
	job, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), "saved-job", metav1.GetOptions{})
	if err != nil || job.Spec.Suspended {
		t.Fatalf("start did not persist resume: job=%v err=%v", job, err)
	}
	var response api.Job
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Name != job.Name || response.UID != job.UID || response.Spec.Suspended {
		t.Fatalf("expected the start write response, got %s", w.Body.String())
	}
	if w.Code != http.StatusOK || f.submitted != 1 || f.restoreRequest.SourceUID != "saved-uid" || f.restoreRequest.SourceRevision != "revision" || f.scope.All || len(f.scope.Tenants) != 1 || f.scope.Tenants[0] != "a" {
		t.Fatalf("synchronous restore: %d %s scope=%#v calls=%d", w.Code, w.Body.String(), f.scope, f.submitted)
	}
}

// The built-in user has a stable ID on the request, while the saved default
// tenant Job can still carry its original "user" creator annotation.
func TestArchivedJobRetainsLegacyCreator(t *testing.T) {
	client := fake.NewSimpleClientset()
	archive := &fakeArchive{client: client, object: json.RawMessage(`{"metadata":{"name":"saved","uid":"archive-uid","annotations":{"rlark.io/created-by":"user"}},"spec":{"tasks":[{"name":"worker"}]}}`)}
	g := NewGateway(DefaultConfig())
	g.kubeClient, g.accessors, g.archiveClient = client, registerAccessors(client), archive
	scope := tenantScope{tenants: []string{tenant.DefaultID}, creatorID: tenant.ReservedUserUserID}
	job, err := g.restoreArchivedJob(t.Context(), scope, "saved", nil, writeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if job.Annotations[coretenant.CreatedByAnnotation] != "user" || !job.Spec.Suspended {
		t.Fatalf("unexpected restored Job: %v", job)
	}
}

func TestArchivedJobChecksPlacementAtStart(t *testing.T) {
	const owner = "te-aaaaaaaaaaaaaaaa"
	for _, tc := range []struct {
		method, from, to string
		status           int
	}{
		{"PUT", "offline", "online", 200}, {"PUT", "online", "offline", 409},
		{"PATCH", "offline", "online", 200}, {"PATCH", "online", "offline", 409},
		{"POST", "offline", "offline", 409}, {"POST", "online", "online", 503},
		{"PUT", "online", "foreign", 403}, {"POST", "foreign", "foreign", 403},
		{"POST", "shared", "shared", 200}, {"PUT", "online", "shared", 200}, {"PATCH", "online", "shared", 200},
		{"PUT", "deleted-node", "online", 200}, {"PUT", "deleted-domain", "online", 200},
		{"PUT", "deleted-node", "foreign", 403}, {"PUT", "deleted-domain", "foreign-domain", 403},
		{"POST", "deleted-node", "online", 403}, {"POST", "deleted-domain", "online", 403},
		{"PATCH", "deleted-node", "online", 403}, {"PATCH", "deleted-domain", "online", 403},
	} {
		t.Run(tc.method+"/"+tc.from+"-to-"+tc.to, func(t *testing.T) {
			stores := newFakeTenancyStores()
			seedTenant(stores, owner, tenant.StatusActive, time.Now())
			seedMembership(stores, "user", owner, tenant.RoleMember)
			g := newTenancyGateway(stores)
			g.config.SyncResources = []string{"jobs"}
			client := fake.NewSimpleClientset()
			for _, name := range []string{"shared", "online", "offline"} {
				addBinding(stores, tenant.UsageBinding{TenantID: owner, ResourceKind: "Node", ResourceName: name, AllowedOperations: []string{tenant.BindingOperationSchedule}})
			}
			for _, name := range []string{"offline", "online", "foreign", "shared"} {
				labels := map[string]string{coretenant.IDLabel: owner}
				if name == "foreign" || name == "shared" {
					labels[coretenant.IDLabel] = "te-bbbbbbbbbbbbbbbb"
				}
				phase := api.ClusterOnline
				if name == "offline" {
					phase = api.ClusterOffline
				}
				cluster := &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}, Spec: api.ClusterSpec{AgentNamespace: name}, Status: api.ClusterStatus{Phase: phase}}
				node := &api.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: name, Labels: labels}, Status: api.NodeStatus{ObservedNodeLabels: map[string]string{"pool": name}, Conditions: []metav1.Condition{{Type: api.ConditionTypeSchedulable, Status: metav1.ConditionTrue}}}}
				domain := &api.Domain{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
				if err := client.Tracker().Add(domain); err != nil {
					t.Fatal(err)
				}
				if err := client.Tracker().Add(cluster); err != nil {
					t.Fatal(err)
				}
				if err := client.Tracker().Add(node); err != nil {
					t.Fatal(err)
				}
			}
			// Isolate missing Domain from missing Node: the other reference stays valid.
			placement := func(target string) (domain, pool string) {
				switch target {
				case "deleted-domain", "foreign-domain":
					return strings.TrimSuffix(target, "-domain"), "online"
				default:
					return "online", target
				}
			}
			oldDomain, oldPool := placement(tc.from)
			newDomain, newPool := placement(tc.to)
			object := fmt.Sprintf(`{"metadata":{"name":"saved","uid":"source","labels":{"rlark.io/tenant-id":%q},"annotations":{"rlark.io/created-by":"user"}},"spec":{"domain":%q,"tasks":[{"name":"worker","placement":{"nodeSelector":{"pool":%q}}}]}}`, owner, oldDomain, oldPool)
			archive := &fakeArchive{object: json.RawMessage(object), client: client}
			g.kubeClient, g.accessors, g.archiveClient = client, registerAccessors(client), archive
			if tc.status == 503 {
				g.accessors["jobs"].patch = func(context.Context, string, string, []byte) (any, error) {
					return nil, apierrors.NewServiceUnavailable("start write failed")
				}
			}
			unsuspend := "false"
			if tc.method == "PATCH" && tc.status == 409 {
				unsuspend = "null"
			}
			w, c := newArchiveContext(fmt.Sprintf(`{"metadata":{"labels":{"rlark.io/tenant-id":"te-bbbbbbbbbbbbbbbb"}},"spec":{"domain":%q,"suspended":%s,"tasks":[{"name":"worker","placement":{"nodeSelector":{"pool":%q}}}]}}`, newDomain, unsuspend, newPool))
			c.Request.Method = tc.method
			c.Request.Header.Set(tenantHeader, owner)
			c.Params = gin.Params{{Key: "name", Value: "saved"}}
			switch tc.method {
			case "POST":
				g.handleStartJob(c)
			case "PATCH":
				g.handleKubePatch("jobs")(c)
			case "PUT":
				g.handleKubeUpdate("jobs")(c)
			}
			if w.Code != tc.status {
				t.Fatalf("status=%d body=%s restores=%d", w.Code, w.Body.String(), archive.submitted)
			}
			job, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), "saved", metav1.GetOptions{})
			if tc.status == http.StatusForbidden {
				if !apierrors.IsNotFound(err) || archive.submitted != 0 {
					t.Fatalf("unauthorized restore: job=%v err=%v restores=%d", job, err, archive.submitted)
				}
				return
			}
			wantDomain, wantPool := oldDomain, oldPool
			if tc.method == "PUT" {
				wantDomain, wantPool = newDomain, newPool
			}
			var created *api.Job
			for _, a := range client.Actions() {
				if a.GetVerb() == "create" && a.GetResource().Resource == "jobs" {
					created = a.(clienttesting.CreateAction).GetObject().(*api.Job)
					break
				}
			}
			if archive.submitted != 1 || created == nil || len(created.Spec.Tasks) != 1 || !created.Spec.Suspended || created.Spec.Domain != wantDomain || created.Spec.Tasks[0].Placement.NodeSelector["pool"] != wantPool || coretenant.IDOf(created) != owner {
				t.Fatalf("incorrect initial restore: %+v", created)
			}
			if tc.status == 200 {
				wantDomain, wantPool = newDomain, newPool
			}
			if err != nil || job.Spec.Suspended != (tc.status != 200) || job.Spec.Domain != wantDomain || job.Spec.Tasks[0].Placement.NodeSelector["pool"] != wantPool {
				t.Fatalf("unexpected stored state: job=%v err=%v", job, err)
			}
		})
	}
}

func TestJobStartPlacementReadFailure(t *testing.T) {
	const saved = `{"metadata":{"name":"saved","uid":"source","labels":{"rlark.io/tenant-id":"a"}},"spec":{"tasks":[{"name":"worker","placement":{"nodeSelector":{"pool":"gpu"}}}]}}`
	for _, resource := range []string{"clusters", "nodes"} {
		for _, method := range []string{"POST", "PUT", "PATCH"} {
			t.Run(method+"/"+resource, func(t *testing.T) {
				client := fake.NewSimpleClientset()
				client.PrependReactor("list", resource, func(clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, context.DeadlineExceeded
				})
				g := NewGateway(DefaultConfig())
				g.kubeClient, g.accessors = client, registerAccessors(client)
				g.archiveClient = &fakeArchive{client: client, object: json.RawMessage(saved)}
				g.users = stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"a"}}}
				w, c := newArchiveContext(`{"spec":{"suspended":false,"tasks":[{"name":"worker","placement":{"nodeSelector":{"pool":"gpu"}}}]}}`)
				c.Params = gin.Params{{Key: "name", Value: "saved"}}
				c.Request.Method = method
				switch method {
				case "POST":
					g.handleStartJob(c)
				case "PUT":
					g.handleKubeUpdate("jobs")(c)
				case "PATCH":
					g.handleKubePatch("jobs")(c)
				}
				var response ErrorResponse
				if w.Code != http.StatusServiceUnavailable || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Code != CodeUpstreamUnavailable {
					t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
				}
				job, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), "saved", metav1.GetOptions{})
				if err != nil || !job.Spec.Suspended {
					t.Fatalf("expected paused restore: job=%v err=%v", job, err)
				}
			})
		}
	}
}

func TestGetForWritePreservesRequestBody(t *testing.T) {
	const body = `{ "metadata": {"name":"saved", "uid":"source-uid", "resourceVersion":"9", "finalizers":["old"]} }`
	for _, tc := range []struct {
		name, body, wantUID string
		calls, restores     int
	}{
		{"active", body, "source-uid", 0, 0},
		{"restore with source identity", body, "new", 2, 1},
		{"restore without source identity", `{ "spec": {"suspended":true} }`, "new", 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			if tc.name == "active" {
				if err := client.Tracker().Add(&api.Job{ObjectMeta: metav1.ObjectMeta{Name: "saved", UID: "source-uid", ResourceVersion: "9", Labels: map[string]string{coretenant.IDLabel: "a"}}}); err != nil {
					t.Fatal(err)
				}
			}
			archive := &fakeArchive{client: client, object: json.RawMessage(`{"metadata":{"name":"saved","uid":"source-uid","resourceVersion":"9","labels":{"rlark.io/tenant-id":"a"}}}`)}
			g := NewGateway(DefaultConfig())
			g.accessors, g.archiveClient = registerAccessors(client), archive
			body := []byte(tc.body)
			obj, err := g.getForWrite(t.Context(), tenantScope{tenants: []string{"a"}}, "jobs", "", "saved", writeRequest{body: body})
			if err != nil {
				t.Fatal(err)
			}
			if obj == nil || obj.GetName() != "saved" || string(obj.GetUID()) != tc.wantUID || string(body) != tc.body {
				t.Fatalf("object=%v body=%s; want UID %q and original body %s", obj, body, tc.wantUID, tc.body)
			}
			if archive.calls != tc.calls || archive.submitted != tc.restores {
				t.Fatalf("archive calls=%d restores=%d; want %d and %d", archive.calls, archive.submitted, tc.calls, tc.restores)
			}
		})
	}
}

func TestGetForWriteReturnsLookupErrorWithoutRestore(t *testing.T) {
	notFound := apierrors.NewNotFound(api.GroupVersion.WithResource("jobs").GroupResource(), "saved")
	for _, tc := range []struct {
		name, resource string
		lookupErr      error
		archiveEnabled bool
		hasClient      bool
	}{
		{"non-Job", "tasks", apierrors.NewNotFound(api.GroupVersion.WithResource("tasks").GroupResource(), "saved"), true, true},
		{"archive disabled", "jobs", notFound, false, true},
		{"no archive client", "jobs", notFound, true, false},
		{"KCP unavailable", "jobs", apierrors.NewServiceUnavailable("lookup failed"), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGateway(DefaultConfig())
			if !tc.archiveEnabled {
				g.config.SyncResources = nil
			}
			archive := &fakeArchive{}
			if tc.hasClient {
				g.archiveClient = archive
			}
			g.accessors = registerAccessors(fake.NewSimpleClientset())
			g.accessors[tc.resource].get = func(context.Context, string, string, metav1.GetOptions) (any, error) { return nil, tc.lookupErr }
			obj, err := g.getForWrite(t.Context(), tenantScope{tenants: []string{"a"}}, tc.resource, "", "saved", writeRequest{body: []byte(`{}`)})
			if err != tc.lookupErr || obj != nil || archive.calls != 0 {
				t.Fatalf("object=%v err=%v archive calls=%d; want original lookup error only", obj, err, archive.calls)
			}
		})
	}
}

func TestJobMergeMetadata(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{"", false}, {"mergeMetadata=false", false}, {"mergeMetadata=true", true},
		{"other=%zz&mergeMetadata=true", true},
	} {
		if got, err := jobMergeMetadata(tc.query); err != nil || got != tc.want {
			t.Errorf("query %q: got %t, %v; want %t", tc.query, got, err, tc.want)
		}
	}
}

func TestJobPutRejectsInvalidMergeMetadata(t *testing.T) {
	for _, query := range []string{"mergeMetadata=ture", "mergeMetadata=", "mergeMetadata", "mergeMetadata=1", "mergeMetadata=TRUE", "mergeMetadata=true&mergeMetadata=false", "mergeMetadata=%zz"} {
		t.Run(query, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			archive := &fakeArchive{}
			g := NewGateway(DefaultConfig())
			g.kubeClient, g.accessors, g.archiveClient = client, registerAccessors(client), archive
			g.users = stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"a"}}}
			w, c := newArchiveContext(`{}`)
			c.Request.Method, c.Request.URL.RawQuery = http.MethodPut, query
			c.Params = gin.Params{{Key: "name", Value: "saved"}}
			g.handleKubeUpdate("jobs")(c)
			var response ErrorResponse
			if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Code != CodeInvalidQueryParameter || response.Details["parameter"] != "mergeMetadata" {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if archive.calls != 0 || len(client.Actions()) != 0 {
				t.Fatalf("invalid query reached storage: archive=%d actions=%v", archive.calls, client.Actions())
			}
		})
	}
}

func TestRestoredJobWriteConflict(t *testing.T) {
	const saved = `{"metadata":{"name":"saved","uid":"source","resourceVersion":"9","labels":{"rlark.io/tenant-id":"a"}},"spec":{"tasks":[{"name":"old"}]}}`
	const tags = `{"spec":{"tags":[{"key":"team","values":["a"]}]}}`
	const restart = `{"metadata":{"uid":"source","resourceVersion":"9"},"spec":{"tasks":[{"name":"edited"}],"suspended":false}}`
	for _, tc := range []struct {
		name, method, body string
		status, writes     int
	}{
		{"tags", "PATCH", tags, 200, 2}, {"restart", "PUT", restart, 200, 2},
		{"old finalizers", "PUT", `{"metadata":{"uid":"source","resourceVersion":"9","finalizers":["old"]},"spec":{"tasks":[{"name":"edited"}],"suspended":false}}`, 200, 2},
		{"explicit status", "PUT", `{"spec":{"tasks":[{"name":"edited"}],"suspended":false},"status":null}`, 409, 1},
		{"placement read failed on retry", "PUT", restart, 503, 1},
		{"concurrent spec", "PUT", restart, 409, 1}, {"concurrent annotation", "PATCH", tags, 409, 1},
		{"replaced", "PATCH", tags, 409, 1}, {"deleting", "PUT", restart, 409, 1},
		{"hidden tenant", "PATCH", tags, 404, 1}, {"deleted", "PUT", restart, 404, 1},
		{"explicit finalizers", "PATCH", `{"metadata":{"finalizers":null}}`, 409, 1},
		{"restart after four conflicts", "PUT", restart, 200, 5}, {"persistent PUT conflicts", "PUT", restart, 409, 5},
		{"tags after four conflicts", "PATCH", tags, 200, 5}, {"persistent PATCH conflicts", "PATCH", tags, 409, 5},
		{"active", "PUT", restart, 409, 1},
		{"active", "POST", "", 200, 2},
		{"start after four conflicts", "POST", "", 200, 5},
		{"persistent start conflicts", "POST", "", 409, 5},
		{"placement read failed on retry", "POST", "", 503, 1},
		{"concurrent spec", "POST", "", 409, 1}, {"concurrent annotation", "POST", "", 409, 1},
		{"replaced", "POST", "", 409, 1}, {"deleting", "POST", "", 409, 1},
		{"hidden tenant", "POST", "", 404, 1}, {"deleted", "POST", "", 404, 1},
	} {
		run := func(t *testing.T) {
			client := fake.NewSimpleClientset()
			g := NewGateway(DefaultConfig())
			g.kubeClient, g.accessors = client, registerAccessors(client)
			archive := &fakeArchive{client: client, object: json.RawMessage(saved)}
			g.archiveClient = archive
			g.users = stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"a"}}}
			if tc.name == "active" {
				var active api.Job
				if err := json.Unmarshal([]byte(saved), &active); err != nil {
					t.Fatal(err)
				}
				active.Spec.Suspended = true
				if err := client.Tracker().Add(&active); err != nil {
					t.Fatal(err)
				}
			}
			writes := 0
			if tc.name == "placement read failed on retry" {
				client.PrependReactor("list", "clusters", func(clienttesting.Action) (bool, runtime.Object, error) {
					if writes > 0 {
						return true, nil, apierrors.NewServiceUnavailable("cluster list unavailable")
					}
					return false, nil, nil
				})
			}
			verb := "patch"
			if tc.method == "PUT" {
				verb = "update"
			}
			var lastWrite time.Time
			backoff := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond}
			client.PrependReactor(verb, "jobs", func(action clienttesting.Action) (bool, runtime.Object, error) {
				if writes > 0 {
					if writes > len(backoff) || time.Since(lastWrite) != backoff[writes-1] {
						t.Fatalf("unexpected retry %d after %v", writes, time.Since(lastWrite))
					}
				}
				lastWrite = time.Now()
				writes++
				res := action.GetResource()
				obj, err := client.Tracker().Get(res, "", "saved")
				if err != nil {
					t.Fatal(err)
				}
				live := obj.(*api.Job)
				var binding metav1.PartialObjectMetadata
				if verb == "patch" {
					if err := json.Unmarshal(action.(clienttesting.PatchAction).GetPatch(), &binding); err != nil {
						t.Fatal(err)
					}
				} else {
					binding.ObjectMeta = action.(clienttesting.UpdateAction).GetObject().(*api.Job).ObjectMeta
				}
				if binding.UID != live.UID || binding.ResourceVersion != live.ResourceVersion {
					t.Fatalf("write %d bound to %s/%s, live %s/%s", writes, binding.UID, binding.ResourceVersion, live.UID, live.ResourceVersion)
				}
				switch tc.name {
				case "persistent PATCH conflicts", "persistent PUT conflicts", "persistent start conflicts":
					// Every write conflicts.
				case "restart after four conflicts", "tags after four conflicts", "start after four conflicts":
					if writes > 4 {
						return false, nil, nil
					}
				default:
					if writes > 1 {
						return false, nil, nil
					}
				}
				// A controller writes after admission but before KCP applies the mutation.
				live.ResourceVersion = fmt.Sprint(10 + writes)
				live.Finalizers = []string{"cleanup"}
				live.Status.Phase = api.JobPhaseStopped
				switch tc.name {
				case "concurrent spec":
					live.Spec.Domain = "other"
				case "concurrent annotation":
					live.Annotations = map[string]string{"user": "changed"}
				case "replaced":
					live.UID = "different"
				case "deleting":
					now := metav1.Now()
					live.DeletionTimestamp = &now
				case "hidden tenant":
					live.Labels[coretenant.IDLabel] = "b"
				}
				if tc.name == "deleted" {
					err = client.Tracker().Delete(res, "", "saved")
				} else {
					err = client.Tracker().Update(res, live, "")
				}
				if err != nil {
					t.Fatal(err)
				}
				return true, nil, apierrors.NewConflict(res.GroupResource(), "saved", fmt.Errorf("version changed"))
			})
			w, c := newArchiveContext(tc.body)
			c.Params = gin.Params{{Key: "name", Value: "saved"}}
			c.Request.Method = tc.method
			switch tc.method {
			case "POST":
				g.handleStartJob(c)
			case "PUT":
				c.Request.URL.RawQuery = "mergeMetadata=true"
				g.handleKubeUpdate("jobs")(c)
			case "PATCH":
				g.handleKubePatch("jobs")(c)
			}
			wantRestores := 1
			wantUID := "new"
			if tc.name == "active" {
				wantRestores = 0
				wantUID = "source"
			}
			if w.Code != tc.status || writes != tc.writes || archive.submitted != wantRestores {
				t.Fatalf("status=%d writes=%d restores=%d: %s", w.Code, writes, archive.submitted, w.Body.String())
			}
			if tc.status != 200 && tc.name != "placement read failed on retry" {
				return
			}
			job, err := client.RlinfV1alpha1().Jobs().Get(t.Context(), "saved", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if string(job.UID) != wantUID || !reflect.DeepEqual(job.Finalizers, []string{"cleanup"}) {
				t.Fatalf("lost Job identity/finalizer: %+v", job.ObjectMeta)
			}
			if tc.name == "placement read failed on retry" {
				if !job.Spec.Suspended {
					t.Fatal("started restored Job despite failed placement check")
				}
				return
			}
			if tc.method == "POST" {
				var started api.Job
				if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil || started.UID != job.UID || started.ResourceVersion != job.ResourceVersion || started.Spec.Suspended || job.Spec.Suspended || job.Spec.Tasks[0].Name != "old" {
					t.Fatalf("expected successful resume of the same Job: %s", w.Body.String())
				}
			}
			if tc.method == "PUT" && (job.Spec.Suspended || job.Spec.Tasks[0].Name != "edited") || tc.method == "PATCH" && (!job.Spec.Suspended || len(job.Spec.Tags) != 1 || job.Spec.Tags[0].Key != "team") {
				t.Fatalf("unexpected stored spec: %+v", job.Spec)
			}
		}
		t.Run(tc.method+"/"+tc.name, func(t *testing.T) { synctest.Test(t, run) })
	}
}

func TestJobStartConflictRechecksSchedulingGrant(t *testing.T) {
	const owner = "te-aaaaaaaaaaaaaaaa"
	stores := newFakeTenancyStores()
	seedTenant(stores, owner, tenant.StatusActive, time.Now())
	seedMembership(stores, "user", owner, tenant.RoleMember)
	stores.bindings = []tenant.UsageBinding{{
		TenantID: owner, ResourceKind: "Domain", ResourceName: "shared", AllowedOperations: []string{tenant.BindingOperationSchedule},
	}}
	job := &api.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "example", UID: "live", ResourceVersion: "1"},
		Spec:       api.JobSpec{Suspended: true, Domain: "shared"},
	}
	coretenant.SetIdentity(job, owner, "user", "user")
	client := fake.NewSimpleClientset(job, &api.Domain{ObjectMeta: metav1.ObjectMeta{Name: "shared"}})
	g := newTenancyGateway(stores)
	g.kubeClient, g.accessors = client, registerAccessors(client)
	writes := 0
	client.PrependReactor("patch", "jobs", func(action clienttesting.Action) (bool, runtime.Object, error) {
		writes++
		stores.bindings = nil
		updated := job.DeepCopy()
		updated.ResourceVersion = "2"
		updated.Status.Phase = api.JobPhaseStopped
		if err := client.Tracker().Update(action.GetResource(), updated, ""); err != nil {
			t.Fatal(err)
		}
		return true, nil, apierrors.NewConflict(action.GetResource().GroupResource(), job.Name, fmt.Errorf("status changed"))
	})
	w, c := newArchiveContext("")
	c.Params = gin.Params{{Key: "name", Value: job.Name}}
	c.Request.Header.Set(tenantHeader, owner)
	g.handleStartJob(c)
	if w.Code != http.StatusForbidden || writes != 1 {
		t.Fatalf("expected revoked grant to block the second write: status=%d writes=%d", w.Code, writes)
	}
}

func TestJobWriteRestoresBeforeNormalWrite(t *testing.T) {
	const update = `{"metadata":{"name":"saved","uid":"source-uid","resourceVersion":"9","finalizers":["old"],"deletionTimestamp":"2026-12-23T10:00:00Z","labels":{"edited":"yes"}},"spec":{"suspended":false,"tasks":[{"name":"edited"}]}}`
	const patch = `{"metadata":{"annotations":{"rlark.io/restarted-at":"2026-12-23T10:00:00Z"}},"spec":{"suspended":false}}`
	const activeUpdate = `{"metadata":{"uid":"new","resourceVersion":"10","labels":{"edited":"yes"}},"spec":{"tasks":[{"name":"edited"}]}}`
	for _, tc := range []struct {
		name, method, body string
		status, restores   int
		writes             string
	}{
		{"replace", "PUT", update, 200, 1, "create update"},
		{"restart", "PATCH", patch, 200, 1, "create patch"},
		{"tags", "PATCH", `{"spec":{"tags":[{"key":"team","values":["a"]}]}}`, 200, 1, "create patch"},
		{"active", "PATCH", patch, 200, 0, "patch"},
		{"display name", "PATCH", `{"metadata":{"uid":"source-uid","resourceVersion":"9","annotations":{"rlark.io/display-name":"edited"}}}`, 200, 1, "create patch"},
		{"active replace", "PUT", activeUpdate, 200, 0, "update"},
		{"form edit", "PUT", activeUpdate, 200, 0, "update"},
		{"same name new UID", "PUT", strings.Replace(activeUpdate, `"uid":"new"`, `"uid":"previous"`, 1), 409, 0, ""},
		{"active stale version", "PATCH", `{"metadata":{"uid":"new","resourceVersion":"9"}}`, 409, 0, ""},
		{"other tenant", "PATCH", `{"metadata":{"uid":"previous"}}`, 404, 0, ""},
		{"missing", "PATCH", patch, 404, 0, ""},
		{"occupied", "PATCH", patch, 409, 1, ""},
		{"stale", "PUT", `{"metadata":{"name":"saved","uid":"old","resourceVersion":"9"}}`, 409, 0, ""},
		{"stale version", "PUT", strings.Replace(update, `"resourceVersion":"9"`, `"resourceVersion":"8"`, 1), 409, 0, ""},
		{"quota", "PATCH", `{"spec":{"tags":[{"key":"too-long-for-quota"}]}}`, 400, 0, ""},
		{"lookup failed", "PUT", update, 503, 0, ""},
		{"snapshot lookup timeout", "PUT", update, 503, 0, ""},
		{"invalid restore response", "PATCH", patch, 503, 1, ""},
		{"invalid request body", "PATCH", `{`, 400, 0, ""},
		{"missing replacement spec", "PUT", `{}`, 400, 0, ""},
		{"empty replacement tasks", "PUT", `{"spec":{"tasks":[]}}`, 400, 0, ""},
		{"write failed", "PATCH", patch, 503, 1, "create"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			f := &fakeArchive{client: client, object: json.RawMessage(`{"metadata":{"name":"saved","uid":"source-uid","resourceVersion":"9","deletionTimestamp":"2026-12-23T10:00:00Z","labels":{"rlark.io/tenant-id":"a"}},"spec":{"domain":"saved","tasks":[{"name":"worker"}]}}`)}
			g := NewGateway(DefaultConfig())
			g.kubeClient, g.accessors, g.archiveClient = client, registerAccessors(client), f
			g.users = stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"a"}}}
			switch tc.name {
			case "active", "active replace", "form edit", "same name new UID", "active stale version", "other tenant":
				owner := "a"
				if tc.name == "other tenant" {
					owner = "b"
				}
				if err := client.Tracker().Add(&api.Job{ObjectMeta: metav1.ObjectMeta{Name: "saved", UID: "new", ResourceVersion: "10", Labels: map[string]string{coretenant.IDLabel: owner, "custom": "keep"}, Annotations: map[string]string{"note": "keep", coretenant.CreatedByAnnotation: "creator"}, Finalizers: []string{"active-cleanup"}, OwnerReferences: []metav1.OwnerReference{{UID: "owner"}}}}); err != nil {
					t.Fatal(err)
				}
			case "occupied":
				f.restoreErr = &coreclient.Error{Status: tc.status}
			case "missing":
				f.err = &coreclient.Error{Status: tc.status}
			case "snapshot lookup timeout":
				f.err = context.DeadlineExceeded
			case "invalid restore response":
				f.restoreErr = json.Unmarshal([]byte(`{`), &api.Job{})
			case "lookup failed":
				g.accessors["jobs"].get = func(context.Context, string, string, metav1.GetOptions) (any, error) {
					return nil, apierrors.NewServiceUnavailable("lookup failed")
				}
			case "write failed":
				g.accessors["jobs"].patch = func(context.Context, string, string, []byte) (any, error) {
					return nil, apierrors.NewServiceUnavailable("patch failed")
				}
			}
			w, c := newArchiveContext(tc.body)
			if tc.name == "form edit" {
				c.Request.URL.RawQuery = "mergeMetadata=true"
			}
			c.Request.Method = tc.method
			c.Params = gin.Params{{Key: "name", Value: "saved"}}
			if tc.method == http.MethodPut {
				g.handleKubeUpdate("jobs")(c)
			} else {
				g.handleKubePatch("jobs")(c)
			}
			var writes []string
			for _, action := range client.Actions() {
				if action.GetResource().Resource == "jobs" && action.GetVerb() != "get" {
					writes = append(writes, action.GetVerb())
					if action.GetVerb() == "create" && !action.(clienttesting.CreateAction).GetObject().(*api.Job).Spec.Suspended {
						t.Fatal("restored old spec was runnable before the edit")
					}
					if action.GetVerb() == "patch" {
						var binding metav1.PartialObjectMetadata
						if err := json.Unmarshal(action.(clienttesting.PatchAction).GetPatch(), &binding); err != nil || binding.UID != "new" || binding.ResourceVersion != "10" {
							t.Fatalf("patch not bound to live target: %+v (%v)", binding.ObjectMeta, err)
						}
					}
					if action.GetVerb() == "update" {
						job := action.(clienttesting.UpdateAction).GetObject().(*api.Job)
						if job.UID != "new" || job.ResourceVersion != "10" || job.DeletionTimestamp != nil || job.Labels["edited"] != "yes" {
							t.Fatalf("unexpected PUT metadata: %+v", job.ObjectMeta)
						}
						if tc.name == "active replace" || tc.name == "form edit" {
							wantLabels := map[string]string{coretenant.IDLabel: "a", "edited": "yes"}
							wantAnnotations := map[string]string{coretenant.CreatedByAnnotation: "creator"}
							if tc.name == "form edit" {
								wantLabels["custom"], wantAnnotations["note"] = "keep", "keep"
							}
							if !reflect.DeepEqual(job.Labels, wantLabels) || !reflect.DeepEqual(job.Annotations, wantAnnotations) || !reflect.DeepEqual(job.Finalizers, []string{"active-cleanup"}) || len(job.OwnerReferences) != 1 || job.OwnerReferences[0].UID != "owner" {
								t.Fatalf("unexpected replacement metadata: %+v", job.ObjectMeta)
							}
						} else if len(job.Finalizers) != 0 {
							t.Fatalf("replayed source finalizers: %v", job.Finalizers)
						}
					}
				}
			}
			if w.Code != tc.status || f.submitted != tc.restores || strings.Join(writes, " ") != tc.writes {
				t.Fatalf("status=%d body=%s restores=%d writes=%v", w.Code, w.Body.String(), f.submitted, writes)
			}
			if tc.status == http.StatusServiceUnavailable {
				var response ErrorResponse
				if json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Code != CodeUpstreamUnavailable {
					t.Fatalf("expected upstream failure, got %s", w.Body.String())
				}
			}
			if tc.restores != 0 && (f.restoreRequest.SourceUID != "source-uid" || f.restoreRequest.SourceRevision != "revision" || f.scope.All || !reflect.DeepEqual(f.scope.Tenants, []string{"a"})) {
				t.Fatalf("scope=%+v", f.scope)
			}
			if tc.status != 200 || tc.restores == 0 {
				return
			}
			var job api.Job
			if json.Unmarshal(w.Body.Bytes(), &job) != nil || len(job.Spec.Tasks) != 1 ||
				tc.method == "PATCH" && (job.UID != "new" || len(job.Finalizers) != 0) {
				t.Fatalf("unexpected Job: %s", w.Body.String())
			}
			if job.Spec.Suspended != (tc.name == "tags" || tc.name == "display name") ||
				tc.name == "display name" && job.Annotations["rlark.io/display-name"] != "edited" ||
				tc.name == "replace" && (job.Spec.Tasks[0].Name != "edited" || job.Spec.Domain != "") ||
				tc.name == "restart" && (job.Annotations["rlark.io/restarted-at"] == "" || job.Spec.Domain != "saved") ||
				tc.name == "tags" && len(job.Spec.Tags) != 1 {
				t.Fatalf("expected the write result, not the restore response: %s", w.Body.String())
			}
		})
	}
}

func TestResourceReadsUseCoreArchiveAndDoNotFallBackOnErrors(t *testing.T) {
	for _, read := range []string{"list", "get", "tags"} {
		for _, status := range []int{200, 403, 404, 409, 503} {
			t.Run(fmt.Sprintf("%s/%d", read, status), func(t *testing.T) {
				archive := &fakeArchive{object: json.RawMessage(`{"metadata":{"name":"saved","labels":{"rlark.io/tenant-id":"a"}}}`)}
				if status != 200 {
					archive.err = &coreclient.Error{Status: status}
				}
				g := NewGateway(DefaultConfig())
				g.archiveClient = archive
				g.users = stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"a"}}}
				// No Kubernetes client is injected: an archive failure must not fall back.
				w, c := newArchiveContext("")
				c.Request = httptest.NewRequest(http.MethodGet, "/jobs?limit=10", nil)
				c.Params = gin.Params{{Key: "name", Value: "saved"}}
				switch read {
				case "list":
					g.handleList("jobs")(c)
				case "get":
					g.handleGet("jobs")(c)
				case "tags":
					g.handleListJobTags(c)
				}
				if w.Code != status || archive.calls != 1 || archive.scope.All || !reflect.DeepEqual(archive.scope.Tenants, []string{"a"}) {
					t.Fatalf("response=%d %s archive=%#v", w.Code, w.Body.String(), archive)
				}
				if status == 200 && read != "tags" && !strings.Contains(w.Body.String(), `"name":"saved"`) {
					t.Fatal("snapshot not returned")
				}
			})
		}
	}
}
