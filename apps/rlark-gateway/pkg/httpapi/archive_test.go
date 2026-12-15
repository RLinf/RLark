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

	"github.com/gin-gonic/gin"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/coreclient"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type fakeArchive struct {
	err       error
	scope     archiveapi.Scope
	submitted int
	calls     int
	object    json.RawMessage
}

func (f *fakeArchive) RestoreJob(_ context.Context, scope archiveapi.Scope, name string) (*api.Job, error) {
	f.scope = scope
	f.calls++
	f.submitted++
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
	return &archiveapi.Snapshot{Ref: archiveapi.Ref{Kind: "jobs", Name: q.Ref.Name, UID: "source-uid"}, Revision: "revision", Object: f.object}, f.err
}
func (f *fakeArchive) Tags(_ context.Context, q archiveapi.Query) ([]archiveapi.Tag, error) {
	f.scope = q.Scope
	f.calls++
	return []archiveapi.Tag{}, f.err
}
func unavailableArchive() *fakeArchive {
	return &fakeArchive{err: &coreclient.Error{Status: http.StatusNotFound}}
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

func TestArchivedJobStartReturnsCreatedJobSynchronously(t *testing.T) {
	f := &fakeArchive{}
	g := NewGateway(DefaultConfig())
	g.archiveClient = f
	g.users = stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{"a"}}}
	w, c := newArchiveContext(`{"scope":{"all":true}}`)
	c.Params = gin.Params{{Key: "name", Value: "saved-job"}}
	scope, ok := g.tenantScopeFor(c, "jobs")
	if !ok {
		t.Fatal("tenant scope rejected")
	}
	g.restoreCoreJob(c, scope)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"saved-job"`) || f.submitted != 1 || f.scope.All || len(f.scope.Tenants) != 1 || f.scope.Tenants[0] != "a" {
		t.Fatalf("synchronous restore: %d %s scope=%#v calls=%d", w.Code, w.Body.String(), f.scope, f.submitted)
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
