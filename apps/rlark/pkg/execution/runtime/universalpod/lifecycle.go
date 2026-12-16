package universalpod

import (
	"context"
	"fmt"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	unit "github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
)

// Stop maintains a stopped run without deleting its execution resource.
func (p *Provider) Stop(ctx context.Context, task runtime.TaskIdentity, ref runtime.ObjectRef) error {
	pod, err := p.read(ctx, ref)
	if err != nil {
		return err
	}
	if err := p.owned(pod, task); err != nil {
		return err
	}
	if pod.Spec.Execution.Stopped {
		return nil
	}
	next := pod.DeepCopy()
	next.Spec.Execution.Stopped = true
	next.Spec.Execution.Version++
	_, err = p.store.Update(ctx, next)
	return err
}

// StartNewRun records one identifiable operation on an already-cleaned unit.
// Retrying the same receipt returns the committed run; it never creates another.
func (p *Provider) StartNewRun(ctx context.Context, task runtime.TaskIdentity, ref runtime.ObjectRef, operation api.UniversalPodRunOperation) (runtime.ObjectRef, error) {
	if err := validTask(task); err != nil {
		return runtime.ObjectRef{}, err
	}
	pod, err := p.read(ctx, ref)
	if err != nil {
		return runtime.ObjectRef{}, err
	}
	if err := p.owned(pod, task); err != nil {
		return runtime.ObjectRef{}, err
	}
	if receipt := pod.Spec.Execution.RunOperation; receipt != nil && receipt.ID == operation.ID {
		if *receipt != operation || task.Generation != pod.Spec.Task.Generation {
			return runtime.ObjectRef{}, fmt.Errorf("new-run operation identity reused with different content")
		}
		return p.ref(pod), nil
	}
	if !unit.CleanupConfirmed(pod) || !pod.DeletionTimestamp.IsZero() || task.Generation <= pod.Spec.Task.Generation || operation.ID == "" || operation.PreviousID != pod.Spec.Execution.ID || operation.RequestDigest == "" {
		return runtime.ObjectRef{}, fmt.Errorf("new run requires confirmed cleanup, newer Task generation and matching operation predecessor")
	}
	id, err := newRunID()
	if err != nil {
		return runtime.ObjectRef{}, err
	}
	next := pod.DeepCopy()
	next.Spec.Task.Generation = task.Generation
	next.Spec.Execution = api.UniversalPodExecution{ID: id, Version: pod.Spec.Execution.Version + 1, RunOperation: &operation}
	if err := unit.ValidateTransition(pod, next); err != nil {
		return runtime.ObjectRef{}, err
	}
	updated, err := p.store.Update(ctx, next)
	if err != nil {
		return runtime.ObjectRef{}, err
	}
	return p.ref(updated), nil
}

// ReconcileDeletion completes only this package's cleanup finalizer. A deletion
// that arrives outside Provider.Delete first persists stopped intent, then waits
// for the owning node to report absence for that exact generation and run.
func (p *Provider) ReconcileDeletion(ctx context.Context, namespace, name string) error {
	pod, err := p.store.Get(ctx, namespace, name)
	if err != nil {
		return err
	}
	if err := unit.Validate(pod); err != nil {
		return err
	}
	if pod.Spec.Runtime.ID != string(p.info.ID) || pod.Spec.Runtime.Kind != api.RuntimeKind(p.info.Kind) {
		return fmt.Errorf("UniversalPod runtime mismatch")
	}
	if pod.DeletionTimestamp.IsZero() {
		return nil
	}
	if !pod.Spec.Execution.Stopped {
		next := pod.DeepCopy()
		next.Spec.Execution.Stopped = true
		next.Spec.Execution.Version++
		_, err = p.store.Update(ctx, next)
		return err
	}
	if !unit.CleanupConfirmed(pod) {
		return nil
	}
	next := pod.DeepCopy()
	next.Finalizers = nil
	for _, f := range pod.Finalizers {
		if f != unit.CleanupFinalizer {
			next.Finalizers = append(next.Finalizers, f)
		}
	}
	if len(next.Finalizers) == len(pod.Finalizers) {
		return nil
	}
	_, err = p.store.Update(ctx, next)
	return err
}
