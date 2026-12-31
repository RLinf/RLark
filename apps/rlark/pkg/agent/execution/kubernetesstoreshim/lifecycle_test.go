package kubernetesstoreshim

import (
	"context"
	"testing"
	"time"

	rlarkv1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/sharedcontrolshim"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	managementfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type terminalBackend struct {
	testBackend
	terminal bool
	ensures  int
}

func (b *terminalBackend) Ensure(ctx context.Context, a Assignment) error {
	b.ensures++
	return b.testBackend.Ensure(ctx, a)
}
func (b *terminalBackend) Observe(ctx context.Context, a Assignment) (Observation, error) {
	o, err := b.testBackend.Observe(ctx, a)
	o.Terminal = b.terminal && !a.Stopped
	return o, err
}

func TestExplicitNewRunAndTombstoneRecovery(t *testing.T) {
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	req := testRequest()
	created, err := p.Apply(t.Context(), req)
	require.NoError(t, err)
	b := &terminalBackend{testBackend: testBackend{objects: make(map[string]runtime.Instance)}}
	n, err := NewNode(store, "b", &testAuthority{}, b, time.Now)
	require.NoError(t, err)
	require.NoError(t, n.Reconcile(t.Context(), created.Ref.ID))
	b.terminal = true
	require.NoError(t, n.Reconcile(t.Context(), created.Ref.ID))
	ensures := b.ensures
	// Backend forgets its live terminal flag after reconstruction; durable
	// control evidence still prevents Ensure and implicit replay.
	b.terminal = false
	n, err = NewNode(store, "b", &testAuthority{}, b, time.Now)
	require.NoError(t, err)
	require.NoError(t, n.Reconcile(t.Context(), created.Ref.ID))
	require.Equal(t, ensures, b.ensures)
	req.Task.Generation = 2
	_, err = p.Apply(t.Context(), req)
	require.True(t, fault.Is(err, fault.FailedPrecondition))
	require.NoError(t, p.Delete(t.Context(), runtime.DeleteRequest{Task: req.Task, Ref: created.Ref}))
	require.NoError(t, n.Reconcile(t.Context(), created.Ref.ID))
	cleaned, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	require.True(t, distributed.CleanupConfirmed(cleaned))
	require.NoError(t, p.CompactCleaned(t.Context(), created.Ref, cleaned.ResourceVersion))
	compacted, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	require.True(t, compacted.Compacted)
	require.NotContains(t, string(compacted.Desired.Manifest.Object), "spec")
	p, err = NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	recovered, err := p.RecoverControlState(t.Context())
	require.NoError(t, err)
	require.Len(t, recovered, 1)
	_, err = p.Apply(t.Context(), req)
	require.True(t, fault.Is(err, fault.FailedPrecondition))
	operation := sharedcontrolshim.NewRunRequest{OperationID: "run-2", Previous: created.Ref, ExpectedVersion: compacted.ResourceVersion, Apply: req}
	next, err := p.StartNewRun(t.Context(), operation)
	require.NoError(t, err)
	require.NotEqual(t, created.Ref.UID, next.Ref.UID)
	replayed, err := p.StartNewRun(t.Context(), operation)
	require.NoError(t, err)
	require.Equal(t, next.Ref, replayed.Ref)
	changed := operation
	changed.Apply.Revision.BindingRevision = "different"
	_, err = p.StartNewRun(t.Context(), changed)
	require.True(t, fault.Is(err, fault.Conflict))
	require.NoError(t, n.Reconcile(t.Context(), next.Ref.ID))
	require.Equal(t, ensures+1, b.ensures)
	require.NoError(t, p.Delete(t.Context(), runtime.DeleteRequest{Task: req.Task, Ref: next.Ref}))
	require.NoError(t, n.Reconcile(t.Context(), next.Ref.ID))
	second, err := store.Get(t.Context(), next.Ref.ID)
	require.NoError(t, err)
	req.Task.Generation = 3
	third, err := p.StartNewRun(t.Context(), sharedcontrolshim.NewRunRequest{OperationID: "run-3", Previous: next.Ref, ExpectedVersion: second.ResourceVersion, Apply: req})
	require.NoError(t, err)
	_, err = p.StartNewRun(t.Context(), operation)
	require.True(t, fault.Is(err, fault.Conflict), "late operation cannot resurrect an older predecessor")
	require.True(t, fault.Is(p.Delete(t.Context(), runtime.DeleteRequest{Task: req.Task, Ref: created.Ref}), fault.Conflict))
	require.NotEqual(t, next.Ref.UID, third.Ref.UID)
}

func TestControlAndNodeRunnersConvergeTogether(t *testing.T) {
	scheme := kruntime.NewScheme()
	require.NoError(t, rlarkv1.AddToScheme(scheme))
	task := &rlarkv1.Task{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant", Name: "task", UID: "task-uid", Generation: 1}}
	tasks := managementfake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(task).WithObjects(task).Build()
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	options := distributed.RunnerOptions{Workers: 1, Resync: 10 * time.Millisecond, Timeout: time.Second, RetryMin: time.Millisecond, RetryMax: 20 * time.Millisecond}
	control, err := sharedcontrolshim.NewControlRunner(tasks, buildFixtureHost(t, tasks, p), []string{"tenant"}, options)
	require.NoError(t, err)
	node, err := NewNode(store, "b", &testAuthority{}, &testBackend{objects: make(map[string]runtime.Instance)}, time.Now)
	require.NoError(t, err)
	nodeRunner, err := distributed.NewRunner(node, options)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 2)
	go func() { done <- control.Run(ctx) }()
	go func() { done <- nodeRunner.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(2 * time.Second):
				t.Error("runner failed to exit")
			}
		}
	})
	key := client.ObjectKeyFromObject(task)
	require.Eventually(t, func() bool {
		current := &rlarkv1.Task{}
		return tasks.Get(t.Context(), key, current) == nil && string(current.Status.Phase) == "Running"
	}, 3*time.Second, 10*time.Millisecond)
	current := &rlarkv1.Task{}
	require.NoError(t, tasks.Get(t.Context(), key, current))
	require.NoError(t, tasks.Delete(t.Context(), current))
	require.Eventually(t, func() bool { return apierrors.IsNotFound(tasks.Get(t.Context(), key, &rlarkv1.Task{})) }, 3*time.Second, 10*time.Millisecond)
	records, err := p.RecoverControlState(t.Context())
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.True(t, distributed.CleanupConfirmed(records[0]))
}
