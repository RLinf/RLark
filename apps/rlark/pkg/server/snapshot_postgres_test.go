package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/archive"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestSnapshotHTTPNamespaceScopeAndRestoreBinding(t *testing.T) {
	dsn := os.Getenv("RLARK_ARCHIVE_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RLARK_ARCHIVE_TEST_DB_DSN")
	}
	ctx := context.Background()
	admin := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	schema := "snapshot_http_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	conn := bun.NewDB(sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn), pgdriver.WithConnParams(map[string]any{"search_path": schema}))), pgdialect.New())
	t.Cleanup(func() {
		_ = conn.Close()
		if _, err := admin.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		_ = admin.Close()
	})
	for _, model := range []any{(*db.JobModel)(nil), (*db.LatestJobModel)(nil), (*db.LatestNodeModel)(nil)} {
		if _, err := conn.NewCreateTable().Model(model).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	s := NewServer(DefaultConfig())
	s.archiveStore = archive.NewPostgres(conn)
	for i, ns := range []string{"agent-a", "agent-b"} {
		node := &api.Node{ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: ns, UID: types.UID(ns), Labels: map[string]string{tenant.IDLabel: "team-a"}, CreationTimestamp: metav1.NewTime(time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC))}}
		raw, err := json.Marshal(node)
		if err != nil {
			t.Fatal(err)
		}
		row := &db.LatestNodeModel{BaseResourceModel: db.BaseResourceModel{ID: ns + "/shared", Name: node.Name, Namespace: ns, UID: string(node.UID), Raw: raw, CreatedAt: time.Now()}}
		if _, err := conn.NewInsert().Model(row).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	job := &api.Job{ObjectMeta: metav1.ObjectMeta{Name: "restores", UID: "source-uid", Labels: map[string]string{tenant.IDLabel: "team-a"}}, Spec: api.JobSpec{Tasks: []api.JobTaskTemplate{{Name: "worker"}}}}
	raw, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	base := db.BaseResourceModel{ID: job.Name, Name: job.Name, UID: string(job.UID), Raw: raw, CreatedAt: time.Now()}
	if _, err := conn.NewInsert().Model(&db.LatestJobModel{BaseResourceModel: base}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	base.ID += "/source-uid"
	if _, err := conn.NewInsert().Model(&db.JobModel{BaseResourceModel: base}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(ContextKeyCertMeta, map[string]string{apis.MetaPermissionAdmin: "true"}) })
	s.registerSnapshotRoutes(r.Group("/api/core/v1"))
	request := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	scope := "?scope=" + url.QueryEscape(`{"tenants":["team-a"]}`)
	w := request(http.MethodGet, archiveapi.BasePath+"/nodes"+scope+"&name=shared&order=resourceCreatedAt+desc", "", 200)
	var page archiveapi.Page
	if json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Total != 2 || page.Items[0].Ref.Namespace != "agent-b" || page.Items[0].Resource.ResourceCreatedAt == nil {
		t.Fatalf("global resource page: %s", w.Body.String())
	}
	request(http.MethodGet, archiveapi.BasePath+"/namespaces/agent-a/nodes/resources/shared/latest"+scope, "", 200)
	request(http.MethodGet, archiveapi.BasePath+"/namespaces/agent-a/nodes/resources/shared/latest?scope="+url.QueryEscape(`{"tenants":["other"]}`), "", 404)
	request(http.MethodGet, archiveapi.BasePath+"/namespaces/agent-a/nodes"+scope+"&namespace=agent-b", "", 400)
	s.rlarkClient = fake.NewSimpleClientset()
	w = request(http.MethodGet, archiveapi.BasePath+"/jobs/resources/restores/latest"+scope, "", 200)
	var snapshot archiveapi.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	approved, err := json.Marshal(archiveapi.RestoreRequest{Scope: archiveapi.Scope{Tenants: []string{"team-a"}}, SourceUID: snapshot.Ref.UID, SourceRevision: snapshot.Revision})
	if err != nil {
		t.Fatal(err)
	}
	body := string(approved)
	request(http.MethodPost, archiveapi.BasePath+"/jobs/resources/restores/restore", `{"scope":{"tenants":["team-a"]}}`, 400)
	w = request(http.MethodPost, archiveapi.BasePath+"/jobs/resources/restores/restore", body, 200)
	var restored api.Job
	if json.Unmarshal(w.Body.Bytes(), &restored) != nil || restored.Name != "restores" || !restored.Spec.Suspended {
		t.Fatalf("restore: %s", w.Body.String())
	}
	latest := archiveapi.BasePath + "/jobs/resources/restores/latest"
	request(http.MethodDelete, latest, `{"scope":{"tenants":["team-a"]}}`, 400)
	request(http.MethodDelete, latest, strings.Replace(body, "source-uid", "different", 1), 409)
	request(http.MethodDelete, latest, strings.Replace(body, "team-a", "other", 1), 404)
	request(http.MethodDelete, latest, body, 204)
	request(http.MethodGet, latest+scope, "", 404)
	request(http.MethodGet, archiveapi.BasePath+"/jobs/resources/restores/instances/source-uid"+scope, "", 200)
	request(http.MethodPost, archiveapi.BasePath+"/jobs/resources/restores/restore", body, 404)
}
