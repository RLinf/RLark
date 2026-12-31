package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/rlinf/rlark/apps/rlark/pkg/resourcequery"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
)

func TestClientScopesErrorsAndCancellation(t *testing.T) {
	status := 200
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/core/v1/snapshots/jobs" {
			t.Error("wrong core request")
		}
		var scope archiveapi.Scope
		if json.Unmarshal([]byte(r.URL.Query().Get("scope")), &scope) != nil || scope.All || len(scope.Tenants) != 1 || scope.Tenants[0] != "a" {
			t.Error("scope missing")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"items":[],"total":0}`))
	}))
	defer server.Close()
	c := New(server.URL, server.Client().Transport.(*http.Transport))
	q := archiveapi.Query{Kind: "jobs", View: "latest", Scope: archiveapi.Scope{Tenants: []string{"a"}}}
	if _, err := c.List(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	status = 503
	if _, err := c.List(context.Background(), q); err == nil {
		t.Fatal("upstream failure swallowed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.List(ctx, q); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel lost")
	}
}

func TestResourceTransportUsesNamedPathsAndTypedRestoreSelection(t *testing.T) {
	var expectedMethod, expectedPath string
	var replacement *api.JobSpec
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != expectedMethod || r.URL.Path != expectedPath {
			t.Errorf("request: %s %s", r.Method, r.URL.Path)
		}
		if r.Method == http.MethodDelete {
			var req archiveapi.DeleteJobRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !reflect.DeepEqual(req.Scope.Tenants, []string{"a"}) || req.SourceUID != "uid" || req.SourceRevision != "revision" {
				t.Error("delete intent missing")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost {
			var req archiveapi.RestoreRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Scope.Tenants) != 1 || req.Scope.Tenants[0] != "a" || req.SourceUID != "uid" || req.SourceRevision != "revision" {
				t.Error("restore intent missing")
			}
			if !reflect.DeepEqual(req.ReplacementSpec, replacement) {
				t.Errorf("replacement spec: got %+v, want %+v", req.ReplacementSpec, replacement)
			}
		} else if r.URL.Query().Get("scope") == "" {
			t.Error("delegated scope missing")
		}
		_, _ = w.Write([]byte(`{"items":[],"id":"op"}`))
	}))
	defer upstream.Close()
	c := New(upstream.URL, upstream.Client().Transport.(*http.Transport))
	scope := archiveapi.Scope{Tenants: []string{"a"}}
	ctx := context.Background()
	if _, err := c.Get(ctx, archiveapi.Lookup{Scope: scope, Ref: archiveapi.Ref{Kind: "tasks", Name: "worker", UID: "uid"}}); err == nil {
		t.Fatal("instance lookup silently discarded missing Namespace")
	}
	expectedMethod, expectedPath = http.MethodGet, archiveapi.BasePath+"/namespaces/agent-a/tasks"
	if _, err := c.List(ctx, archiveapi.Query{Kind: "tasks", View: "instances", Scope: scope, Options: resourcequery.ListOptions{Namespace: "agent-a", Limit: 10}}); err != nil {
		t.Fatal(err)
	}
	expectedPath = archiveapi.BasePath + "/jobs/resources/restores/latest"
	if _, err := c.Get(ctx, archiveapi.Lookup{Scope: scope, Ref: archiveapi.Ref{Kind: "jobs", Name: "restores"}}); err != nil {
		t.Fatal(err)
	}
	expectedMethod = http.MethodDelete
	if err := c.DeleteJobSnapshot(ctx, archiveapi.DeleteJobRequest{Scope: scope, SourceUID: "uid", SourceRevision: "revision"}, "restores"); err != nil {
		t.Fatal(err)
	}
	expectedMethod = http.MethodGet
	expectedPath = archiveapi.BasePath + "/namespaces/agent-a/tasks/resources/worker/instances/uid"
	if _, err := c.Get(ctx, archiveapi.Lookup{Scope: scope, Ref: archiveapi.Ref{Kind: "tasks", Namespace: "agent-a", Name: "worker", UID: "uid"}}); err != nil {
		t.Fatal(err)
	}
	expectedMethod, expectedPath = http.MethodPost, archiveapi.BasePath+"/jobs/resources/restores/restore"
	req := archiveapi.RestoreRequest{Scope: scope, SourceUID: "uid", SourceRevision: "revision"}
	if _, err := c.RestoreJob(ctx, req, "restores"); err != nil {
		t.Fatal(err)
	}
	replacement = &api.JobSpec{Domain: "new", Tasks: []api.JobTaskTemplate{{Name: "edited"}}}
	req.ReplacementSpec = replacement
	if _, err := c.RestoreJob(ctx, req, "restores"); err != nil {
		t.Fatal(err)
	}
}
