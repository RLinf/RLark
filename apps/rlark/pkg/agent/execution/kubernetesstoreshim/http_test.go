package kubernetesstoreshim

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/nodeaccessshim"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/stretchr/testify/require"
)

func TestNodeExecutesThroughHTTPAccess(t *testing.T) {
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	created, err := p.Apply(t.Context(), testRequest())
	require.NoError(t, err)
	record, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	subject := nodeaccessshim.Session{ID: "session", Node: record.NodeIdentity(), RuntimeID: "test", Execute: true, Cleanup: true}
	sessions := &fixtureSession{session: subject}
	access, err := nodeaccessshim.New(store, subject, sessions, time.Now)
	require.NoError(t, err)
	// This fixture authenticates a test transport subject, not a production
	// certificate. The factory is invoked on every request; payloads grant nothing.
	handler, err := nodeaccessshim.NewHandler(nodeaccessshim.AccessFactoryFunc(func(r *http.Request) (*nodeaccessshim.Access, error) {
		if r.Header.Get("Authorization") != "fixture" {
			return nil, fault.New(fault.PermissionDenied, "test subject missing")
		}
		return access, nil
	}))
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := nodeaccessshim.NewClient(server.URL, authenticatedDoer{client: server.Client()})
	require.NoError(t, err)
	listed, err := client.List(t.Context())
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, record.ResourceVersion, listed[0].ResourceVersion, "CAS token survives the wire")
	backend := &testBackend{objects: make(map[string]runtime.Instance)}
	node, err := distributed.NewNode(client, subject.Node, client, backend)
	require.NoError(t, err)
	require.NoError(t, node.Reconcile(t.Context(), record.Key))
	instances, err := p.ListInstances(t.Context(), runtime.InstanceQuery{Task: record.Task, Workloads: []runtime.ObjectRef{record.Ref}})
	require.NoError(t, err)
	require.Len(t, instances.Instances, 1)
	req := testRequest()
	req.Task.Generation++
	_, err = p.Apply(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, node.Reconcile(t.Context(), record.Key))
	require.NoError(t, p.Delete(t.Context(), runtime.DeleteRequest{Task: req.Task, Ref: record.Ref}))
	require.NoError(t, node.Reconcile(t.Context(), record.Key))
	cleaned, err := store.Get(t.Context(), record.Key)
	require.NoError(t, err)
	require.True(t, distributed.CleanupConfirmed(cleaned))
	// A valid replacement session cannot be borrowed by a client bound to the
	// original authenticated subject. Errors retain their domain code on the wire.
	sessions.session.ID = "replacement"
	_, err = client.Get(t.Context(), record.Key)
	require.True(t, fault.Is(err, fault.PermissionDenied))
	unauthenticated, err := nodeaccessshim.NewClient(server.URL, server.Client())
	require.NoError(t, err)
	_, err = unauthenticated.List(t.Context())
	require.True(t, fault.Is(err, fault.PermissionDenied))
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = client.List(canceled)
	require.ErrorIs(t, err, context.Canceled)
}

type authenticatedDoer struct{ client *http.Client }

func (d authenticatedDoer) Do(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "fixture")
	return d.client.Do(r)
}
