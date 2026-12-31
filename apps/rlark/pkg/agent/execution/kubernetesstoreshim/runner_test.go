package kubernetesstoreshim

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/nodeaccessshim"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/reconcile"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/util/retry"
)

func TestRunnerScansRetriesAndRecoversWithoutNotifications(t *testing.T) {
	store, err := NewKubernetesStore(testAPI(), "control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	created, err := p.Apply(t.Context(), testRequest())
	require.NoError(t, err)
	record, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	session := nodeaccessshim.Session{ID: "active", Node: record.NodeIdentity(), RuntimeID: "test", Execute: true, Cleanup: true}
	access, err := nodeaccessshim.New(store, session, &fixtureSession{session: session}, time.Now)
	require.NoError(t, err)
	backend := &testBackend{objects: make(map[string]runtime.Instance), loseCreateReply: true}
	node, err := distributed.NewNode(access, session.Node, access, backend)
	require.NoError(t, err)
	events := make(chan distributed.PassResult, 32)
	runner, err := distributed.NewRunner(node, distributed.RunnerOptions{Workers: 2, Resync: 10 * time.Millisecond, Timeout: time.Second, RetryMin: time.Millisecond, RetryMax: 20 * time.Millisecond, Report: func(_ string, result distributed.PassResult, _ error) {
		select {
		case events <- result:
		default:
		}
	}})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	joined := false
	go func() { done <- runner.Run(ctx) }()
	// Always stop/join before inspecting backend state or returning from a failed
	// assertion, so the test itself owns its worker lifecycle.
	t.Cleanup(func() {
		cancel()
		if joined {
			return
		}
		select {
		case err := <-done:
			require.ErrorIs(t, err, ctx.Err())
		case <-time.After(2 * time.Second):
			t.Error("runner did not stop")
		}
	})
	await := func(predicate func(distributed.PassResult) bool) {
		t.Helper()
		for {
			select {
			case result := <-events:
				if predicate(result) {
					return
				}
			case <-ctx.Done():
				t.Fatal("runner did not converge", ctx.Err())
			}
		}
	}
	await(func(result distributed.PassResult) bool { return result.Retry.Class == reconcile.RetryTransient })
	await(func(result distributed.PassResult) bool { return result.Reason == "ObservationPublished" })
	backend.mu.Lock()
	creates := backend.creates
	backend.mu.Unlock()
	require.Equal(t, 1, creates, "lost response must not duplicate execution")
	// A changed target is picked up by periodic scan, with no event delivery.
	req := testRequest()
	req.Task.Generation = 2
	err = retry.OnError(retry.DefaultBackoff, func(err error) bool { return fault.Is(err, fault.Conflict) }, func() error { _, err := p.Apply(t.Context(), req); return err })
	require.NoError(t, err)
	await(func(result distributed.PassResult) bool {
		current, readErr := store.Get(t.Context(), record.Key)
		return result.Reason == "ObservationPublished" && readErr == nil && current.Observation != nil && current.Observation.Version == current.Version
	})
	require.NoError(t, retry.OnError(retry.DefaultBackoff, func(err error) bool { return fault.Is(err, fault.Conflict) }, func() error { return p.Delete(t.Context(), runtime.DeleteRequest{Task: req.Task, Ref: created.Ref}) }))
	await(func(result distributed.PassResult) bool {
		current, readErr := store.Get(t.Context(), record.Key)
		return result.Reason == "ObservationPublished" && readErr == nil && distributed.CleanupConfirmed(current)
	})
	// Cancellation joins workers; restarting the explicitly owned shell is
	// possible without replacing the durable assignment or backend state.
	cancel()
	err = <-done
	joined = true
	require.True(t, errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
	stopped, cancelStopped := context.WithCancel(t.Context())
	cancelStopped()
	err = runner.Run(stopped)
	require.ErrorIs(t, err, context.Canceled)
	_, err = p.Apply(t.Context(), req)
	require.True(t, fault.Is(err, fault.FailedPrecondition))
}
