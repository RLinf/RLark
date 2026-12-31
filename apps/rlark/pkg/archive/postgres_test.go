package archive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/persistence"
	"github.com/rlinf/rlark/apps/rlark/pkg/resourcequery"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

func metav1UID(s string) types.UID { return types.UID(s) }
func testStore(t *testing.T) *Postgres {
	t.Helper()
	dsn := os.Getenv("RLARK_ARCHIVE_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RLARK_ARCHIVE_TEST_DB_DSN")
	}
	admin := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	name := "archive_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(`CREATE SCHEMA ` + name); err != nil {
		t.Fatal(err)
	}
	conn := bun.NewDB(sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn), pgdriver.WithConnParams(map[string]any{"search_path": name}))), pgdialect.New())
	t.Cleanup(func() {
		_ = conn.Close()
		_, err := admin.Exec(`DROP SCHEMA ` + name + ` CASCADE`)
		if err != nil {
			t.Error(err)
		}
		_ = admin.Close()
	})
	for _, m := range []any{(*db.JobModel)(nil), (*db.LatestJobModel)(nil), (*db.LatestNodeModel)(nil)} {
		if _, err := conn.NewCreateTable().Model(m).Exec(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	return NewPostgres(conn)
}
func seedJob(t *testing.T, s *Postgres, name, uid, owner string) *Snapshot {
	t.Helper()
	job := &api.Job{ObjectMeta: metav1.ObjectMeta{Name: name, UID: metav1UID(uid), Labels: map[string]string{tenant.IDLabel: owner}}, Spec: api.JobSpec{Tasks: []api.JobTaskTemplate{{Name: "worker"}}, Tags: []api.JobTag{{Key: "team", Values: []string{owner}}}}}
	raw, _ := json.Marshal(job)
	base := db.BaseResourceModel{ID: name + "/" + uid, Name: name, UID: uid, Raw: raw, CreatedAt: time.Now()}
	if _, err := s.DB.NewInsert().Model(&db.JobModel{BaseResourceModel: base}).Exec(context.Background()); err != nil {
		t.Fatal(err)
	}
	base.ID = name
	if _, err := s.DB.NewInsert().Model(&db.LatestJobModel{BaseResourceModel: base}).On("CONFLICT(id) DO UPDATE").Set("uid=EXCLUDED.uid").Set("raw=EXCLUDED.raw").Exec(context.Background()); err != nil {
		t.Fatal(err)
	}
	item, err := s.Get(context.Background(), Lookup{Scope: Scope{All: true}, Ref: Ref{Kind: "jobs", Name: name, UID: uid}})
	if err != nil {
		t.Fatal(err)
	}
	return item
}
func TestPostgresSnapshotScopesViewsAndTags(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	seedJob(t, s, "job-a", "uid-old", "a")
	seedJob(t, s, "job-a", "uid-new", "a")
	seedJob(t, s, "job-b", "uid-b", "b")
	q := Query{Scope: Scope{Tenants: []string{"a"}}, Kind: "jobs", View: "instances", Options: resourcequery.ListOptions{Limit: 1}}
	page, err := s.List(ctx, q)
	if err != nil || page.Total != 2 || len(page.Items) != 1 || !page.HasMore {
		t.Fatalf("page: %#v %v", page, err)
	}
	q.View = "latest"
	page, err = s.List(ctx, q)
	if err != nil || page.Total != 1 || page.Items[0].Ref.UID != "uid-new" {
		t.Fatalf("latest: %#v %v", page, err)
	}
	tags, err := s.Tags(ctx, q)
	if err != nil || len(tags) != 1 || len(tags[0].Values) != 1 || tags[0].Values[0] != "a" {
		t.Fatalf("tags: %#v %v", tags, err)
	}
	q.Options.TagSelector = []resourcequery.TagSelector{{Key: "team", Value: "a"}}
	q.Options.LabelSelector = []resourcequery.LabelSelector{{Key: tenant.IDLabel, Op: "in", Value: "a,b"}}
	page, err = s.List(ctx, q)
	if err != nil || page.Total != 1 {
		t.Fatalf("bound filters: %#v %v", page, err)
	}
	if _, err := s.Get(ctx, Lookup{Scope: q.Scope, Ref: Ref{Kind: "jobs", Name: "job-b"}}); !errors.Is(err, ErrNotFound) {
		t.Fatal("cross tenant visible")
	}
	q.Scope = Scope{}
	if _, err := s.List(ctx, q); !errors.Is(err, ErrForbidden) {
		t.Fatal("empty scope allowed")
	}
}

func TestDeleteJobSnapshotFencesLatestAndPreservesHistory(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	source := seedJob(t, s, "training", "uid-a", "a")
	req := archiveapi.DeleteJobRequest{Scope: Scope{Tenants: []string{"a"}}, SourceUID: source.Ref.UID, SourceRevision: source.Revision}
	for _, tc := range []struct {
		scope         Scope
		uid, revision string
		want          error
	}{
		{Scope{}, req.SourceUID, req.SourceRevision, ErrForbidden},
		{Scope{Tenants: []string{"b"}}, req.SourceUID, req.SourceRevision, ErrNotFound},
		{req.Scope, "", req.SourceRevision, ErrInvalid},
		{req.Scope, req.SourceUID, "", ErrInvalid},
		{req.Scope, "another", req.SourceRevision, ErrConflict},
		{req.Scope, req.SourceUID, "stale", ErrConflict},
	} {
		bad := archiveapi.DeleteJobRequest{Scope: tc.scope, SourceUID: tc.uid, SourceRevision: tc.revision}
		if err := s.DeleteJobSnapshot(ctx, bad, "training"); !errors.Is(err, tc.want) {
			t.Fatalf("delete with %+v: %v, want %v", bad, err, tc.want)
		}
	}
	if err := s.DeleteJobSnapshot(ctx, req, "training"); err != nil {
		t.Fatal(err)
	}
	backend := persistence.NewPostgresBackend(s.DB)
	save := func(uid string) {
		t.Helper()
		raw := strings.ReplaceAll(string(source.Object), source.Ref.UID, uid)
		row := db.BaseResourceModel{ID: "training", Name: "training", UID: uid, Raw: []byte(raw), CreatedAt: time.Now()}
		if err := backend.Save(ctx, &db.LatestJobModel{BaseResourceModel: row}); err != nil {
			t.Fatal(err)
		}
	}
	save(req.SourceUID)
	lookup := Lookup{Scope: req.Scope, Ref: Ref{Kind: "jobs", Name: "training"}}
	if _, err := s.Get(ctx, lookup); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted latest visible: %v", err)
	}
	q := Query{Scope: req.Scope, Kind: "jobs", View: "latest", Options: resourcequery.ListOptions{Limit: 1}}
	if page, err := s.List(ctx, q); err != nil || page.Total != 0 || len(page.Items) != 0 || page.HasMore {
		t.Fatalf("latest page: %+v, %v", page, err)
	}
	if tags, err := s.Tags(ctx, q); err != nil || len(tags) != 0 {
		t.Fatalf("tags: %+v, %v", tags, err)
	}
	if _, err := s.Get(ctx, Lookup{Scope: req.Scope, Ref: source.Ref}); err != nil {
		t.Fatalf("history lost: %v", err)
	}
	save("uid-b")
	if err := s.DeleteJobSnapshot(ctx, req, "training"); !errors.Is(err, ErrConflict) {
		t.Fatalf("old deletion affected replacement: %v", err)
	}
	if current, err := s.Get(ctx, lookup); err != nil || current.Ref.UID != "uid-b" {
		t.Fatalf("replacement hidden: %v", err)
	}
}

func TestNamespacedSnapshotLookupRejectsAmbiguity(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for _, namespace := range []string{"cluster-a", "cluster-b"} {
		object := api.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: namespace, UID: metav1UID(namespace)}}
		raw, _ := json.Marshal(object)
		row := db.LatestNodeModel{BaseResourceModel: db.BaseResourceModel{ID: namespace + "/worker", Name: "worker", Namespace: namespace, UID: namespace, Raw: raw, CreatedAt: time.Now()}}
		if _, err := s.DB.NewInsert().Model(&row).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Get(ctx, Lookup{Scope: Scope{All: true}, Ref: Ref{Kind: "nodes", Name: "worker"}}); !errors.Is(err, ErrConflict) {
		t.Fatal("name adopted ambiguous namespace")
	}
	item, err := s.Get(ctx, Lookup{Scope: Scope{All: true}, Ref: Ref{Kind: "nodes", Name: "worker", Namespace: "cluster-b"}})
	if err != nil || item.Ref.Namespace != "cluster-b" {
		t.Fatal("namespace lookup failed")
	}
}

type fakeJobs struct {
	job             *api.Job
	failAfterCreate bool
	creates         int
}

func (f *fakeJobs) Create(_ context.Context, j *api.Job) (*api.Job, error) {
	f.creates++
	if f.job != nil {
		return nil, apierrors.NewAlreadyExists(schema.GroupResource{Resource: "jobs"}, j.Name)
	}
	f.job = j.DeepCopy()
	f.job.UID = metav1UID("created-uid")
	if f.failAfterCreate {
		return nil, errors.New("connection lost after effect")
	}
	return f.job.DeepCopy(), nil
}
func TestPostgresSynchronousRestoreAndExistingTarget(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	source := seedJob(t, s, "source", "uid-source", "a")
	jobs := &fakeJobs{}
	scope := Scope{Tenants: []string{"a"}}
	req := archiveapi.RestoreRequest{Scope: Scope{Tenants: []string{"b"}}, SourceUID: source.Ref.UID, SourceRevision: source.Revision}
	if _, err := s.RestoreJob(ctx, req, "source", jobs); !errors.Is(err, ErrNotFound) {
		t.Fatal("cross-tenant restore accepted")
	}
	req.Scope = scope
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.RestoreJob(cancelled, req, "source", jobs); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation ignored: %v", err)
	}
	job, err := s.RestoreJob(ctx, req, "source", jobs)
	if err != nil || job.Name != "source" || job.UID != "created-uid" || !job.Spec.Suspended || jobs.creates != 1 {
		t.Fatalf("restore: %#v %v", job, err)
	}
	if _, err := s.RestoreJob(ctx, req, "source", jobs); !apierrors.IsAlreadyExists(err) {
		t.Fatal("existing target adopted")
	}
}

func TestSynchronousRestoreReturnsUncertainCreateError(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	source := seedJob(t, s, "source", "uid-source", "a")
	jobs := &fakeJobs{failAfterCreate: true}
	if _, err := s.RestoreJob(ctx, archiveapi.RestoreRequest{Scope: Scope{All: true}, SourceUID: source.Ref.UID, SourceRevision: source.Revision}, "source", jobs); err == nil {
		t.Fatal("create error swallowed")
	}
	if jobs.creates != 1 {
		t.Fatal("create retried automatically")
	}
}

func TestRestoreRequiresApprovedSnapshotVersion(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	source := seedJob(t, s, "restore-version", "first", "a")
	req := archiveapi.RestoreRequest{Scope: Scope{Tenants: []string{"a"}}, SourceUID: source.Ref.UID, SourceRevision: source.Revision}
	jobs := &fakeJobs{}
	replacement := seedJob(t, s, source.Ref.Name, "second", "a")
	req.SourceRevision = replacement.Revision
	if _, err := s.RestoreJob(ctx, req, replacement.Ref.Name, jobs); !errors.Is(err, ErrConflict) || jobs.creates != 0 {
		t.Fatalf("stale UID: creates=%d err=%v", jobs.creates, err)
	}
	req.SourceUID = replacement.Ref.UID

	// Even an update limited to creator metadata invalidates the snapshot Gateway authorized.
	var updated api.Job
	if err := json.Unmarshal(replacement.Object, &updated); err != nil {
		t.Fatal(err)
	}
	tenant.SetIdentity(&updated, replacement.Tenant, "u-creator", "Creator")
	raw, err := json.Marshal(updated)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.NewUpdate().Model((*db.LatestJobModel)(nil)).Set("raw=?::jsonb", string(raw)).Where("id=?", updated.Name).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreJob(ctx, req, updated.Name, jobs); !errors.Is(err, ErrConflict) || jobs.creates != 0 {
		t.Fatalf("stale revision: creates=%d err=%v", jobs.creates, err)
	}
	current, err := s.Get(ctx, Lookup{Scope: req.Scope, Ref: Ref{Kind: "jobs", Name: updated.Name}})
	if err != nil {
		t.Fatal(err)
	}
	req.SourceRevision = current.Revision
	job, err := s.RestoreJob(ctx, req, updated.Name, jobs)
	if err != nil || jobs.creates != 1 {
		t.Fatalf("current snapshot: creates=%d err=%v", jobs.creates, err)
	}
	if job.Annotations[tenant.CreatedByAnnotation] != "u-creator" || job.Annotations[tenant.CreatedByUsernameAnnotation] != "Creator" {
		t.Fatalf("restored creator metadata: %v", job.Annotations)
	}
}

func TestPostgresSharedNodeListAndLookup(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	for _, name := range []string{"shared", "private"} {
		obj := api.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "cluster", UID: metav1UID(name), Labels: map[string]string{tenant.IDLabel: "owner"}}}
		raw, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		row := db.LatestNodeModel{BaseResourceModel: db.BaseResourceModel{ID: "cluster/" + name, Name: name, Namespace: "cluster", UID: name, Raw: raw, CreatedAt: time.Now()}}
		if _, err := s.DB.NewInsert().Model(&row).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	scope := Scope{Tenants: []string{"reader"}, SharedNodes: []string{"shared"}}
	page, err := s.List(ctx, Query{Kind: "nodes", View: "latest", Options: resourcequery.ListOptions{Limit: 10}, Scope: scope})
	if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].Ref.Name != "shared" {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	if _, err := s.Get(ctx, Lookup{Scope: scope, Ref: Ref{Kind: "nodes", Name: "shared", Namespace: "cluster"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, Lookup{Scope: scope, Ref: Ref{Kind: "nodes", Name: "private", Namespace: "cluster"}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("private Node lookup: %v", err)
	}
	seedJob(t, s, "shared", "job-uid", "owner")
	if _, err := s.Get(ctx, Lookup{Scope: scope, Ref: Ref{Kind: "jobs", Name: "shared"}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unrelated Job lookup: %v", err)
	}
}
