package kubernetesstoreshim

import (
	"context"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/nodeaccessshim"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/sharedcontrolshim"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type explicitPlacement struct{ node distributed.NodeIdentity }

func TestUnscopedRecordsCannotDisappearFromInventory(t *testing.T) {
	api := testAPI()
	_, err := api.CoreV1().ConfigMaps("control").Create(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "legacy-record", Labels: map[string]string{storeMarker: "v1"}}, Data: map[string]string{"assignment.json": "{}"}}, metav1.CreateOptions{})
	require.NoError(t, err)
	store, err := NewKubernetesStore(api, "control")
	require.NoError(t, err)
	records, err := store.List(t.Context())
	require.Error(t, err, "unsupported records must block a complete snapshot, not appear absent")
	require.Nil(t, records)
}

func (p explicitPlacement) Node(context.Context, runtime.ApplyRequest) (distributed.NodeIdentity, error) {
	return p.node, nil
}

func TestScopedAccessAndIndependentGrants(t *testing.T) {
	ctx := t.Context()
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	now := time.Now()
	clock := func() time.Time { return now }
	identity := distributed.NodeIdentity{Scope: fixtureScope, NodeID: "b", NodeUID: "b-uid"}
	subject := nodeaccessshim.Session{ID: "session-1", Node: identity, RuntimeID: "test", Execute: true, Cleanup: false}
	gate := &fixtureSession{session: subject}
	access, err := nodeaccessshim.New(store, subject, gate, clock)
	require.NoError(t, err)
	provider, err := sharedcontrolshim.NewProvider(store, identity.Scope, explicitPlacement{identity}, "test", "Test", clock, time.Minute)
	require.NoError(t, err)
	created, err := provider.Apply(ctx, testRequest())
	require.NoError(t, err)
	node, err := distributed.NewNode(access, identity, access, &testBackend{objects: make(map[string]runtime.Instance)})
	require.NoError(t, err)
	require.NoError(t, node.Reconcile(ctx, created.Ref.ID))
	record, err := access.Get(ctx, created.Ref.ID)
	require.NoError(t, err)
	require.True(t, now.Equal(record.Observation.ReceivedAt))
	// Same Task, namespace and candidate name in another scope/runtime are
	// independent records, not conflicting names or inferred tenant mappings.
	for _, variant := range []string{"tenant", "cluster-id", "cluster-uid", "runtime", "node"} {
		foreign := identity
		runtimeID := runtime.ID("test")
		switch variant {
		case "tenant":
			foreign.Scope.TenantID = "other-tenant"
		case "cluster-id":
			foreign.Scope.ClusterID = "other-cluster"
		case "cluster-uid":
			foreign.Scope.ClusterUID = "recreated-cluster"
		case "runtime":
			runtimeID = "another-runtime"
		case "node":
			foreign.NodeID, foreign.NodeUID = "other-node", "other-uid"
		}
		p, err := sharedcontrolshim.NewProvider(store, foreign.Scope, explicitPlacement{foreign}, runtimeID, "Test", clock, time.Minute)
		require.NoError(t, err)
		object, err := p.Apply(ctx, testRequest())
		if variant == "node" {
			require.True(t, fault.Is(err, fault.Conflict), "node changes must not create a second placement")
			continue
		}
		require.NoError(t, err)
		require.NotEqual(t, created.Ref.ID, object.Ref.ID)
		_, err = access.Get(ctx, object.Ref.ID)
		require.True(t, fault.Is(err, fault.PermissionDenied))
		err = access.Publish(ctx, distributed.ObservationPublication{Key: object.Ref.ID})
		require.True(t, fault.Is(err, fault.PermissionDenied))
		_, err = provider.Get(ctx, object.Ref)
		require.True(t, fault.Is(err, fault.Conflict))
	}
	listed, err := access.List(ctx)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	// A new Node object with the same business identity cannot inherit targets.
	recreated := subject
	recreated.Node.NodeUID = "replacement-node-uid"
	replacement, err := nodeaccessshim.New(store, recreated, &fixtureSession{session: recreated}, clock)
	require.NoError(t, err)
	listed, err = replacement.List(ctx)
	require.NoError(t, err)
	require.Empty(t, listed)
	_, err = replacement.Get(ctx, created.Ref.ID)
	require.True(t, fault.Is(err, fault.PermissionDenied))
	// Cleanup can be granted independently from Execute; active session alone
	// does not authorize deletion or even cleanup-confirming publication.
	require.NoError(t, provider.Delete(ctx, runtime.DeleteRequest{Task: testRequest().Task, Ref: created.Ref}))
	require.True(t, fault.Is(node.Reconcile(ctx, created.Ref.ID), fault.PermissionDenied))
	gate.session.Execute, gate.session.Cleanup = false, true
	require.NoError(t, node.Reconcile(ctx, created.Ref.ID))
	cleaned, err := store.Get(ctx, created.Ref.ID)
	require.NoError(t, err)
	require.True(t, distributed.CleanupConfirmed(cleaned))
	// Existing access is pinned to its session even when the resolver observes
	// a valid replacement. It must never silently borrow the new session.
	gate.session.ID = "session-2"
	_, err = access.List(ctx)
	require.True(t, fault.Is(err, fault.PermissionDenied))
	_, err = access.Get(ctx, created.Ref.ID)
	require.True(t, fault.Is(err, fault.PermissionDenied))
	err = access.Publish(ctx, distributed.ObservationPublication{Key: created.Ref.ID})
	require.True(t, fault.Is(err, fault.PermissionDenied))
}

func TestPublicationIsObservationOnlyAndUsesServerTime(t *testing.T) {
	ctx := t.Context()
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	now := time.Now()
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", func() time.Time { return now }, time.Minute)
	require.NoError(t, err)
	created, err := p.Apply(ctx, testRequest())
	require.NoError(t, err)
	before, err := store.Get(ctx, created.Ref.ID)
	require.NoError(t, err)
	session := nodeaccessshim.Session{ID: "active", Node: before.NodeIdentity(), RuntimeID: "test", Execute: true, Cleanup: true}
	access, err := nodeaccessshim.New(store, session, &fixtureSession{session: session}, func() time.Time { return now })
	require.NoError(t, err)
	publication := distributed.ObservationPublication{Key: before.Key, ExpectedVersion: before.ResourceVersion, AssignmentUID: before.Ref.UID, Version: before.Version, Observation: Observation{AssignmentUID: before.Ref.UID, Version: before.Version, Absent: true, ReceivedAt: now.Add(24 * time.Hour)}}
	require.NoError(t, access.Publish(ctx, publication))
	after, err := store.Get(ctx, before.Key)
	require.NoError(t, err)
	require.True(t, now.Equal(after.Observation.ReceivedAt))
	require.Equal(t, before.Desired, after.Desired)
	require.Equal(t, before.Task, after.Task)
	require.Equal(t, before.Ref, after.Ref)
	require.False(t, after.Stopped)
	require.False(t, distributed.CleanupConfirmed(after), "running-target absence cannot confirm cleanup")
	require.True(t, fault.Is(access.Publish(ctx, publication), fault.Conflict), "duplicate old CAS token is rejected")
	// A target update invalidates an in-flight publication without needing
	// node-supplied time or an assumption that requests arrive in order.
	publication.ExpectedVersion = after.ResourceVersion
	req := testRequest()
	req.Task.Generation++
	_, err = p.Apply(ctx, req)
	require.NoError(t, err)
	require.True(t, fault.Is(access.Publish(ctx, publication), fault.Conflict))
}
