// Package node reconciles authorized UniversalPods without reading Task Spec.
// Agent owns its lifecycle; Drivers own local runtime effects.
package node

import (
	"context"
	"errors"
	"fmt"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
)

// Access is the scoped Server boundary, never a management API CRUD client.
// Get revalidates authorization immediately before runtime reconciliation.
type Access interface {
	List(context.Context) ([]api.UniversalPod, error)
	Get(context.Context, string) (*api.UniversalPod, error)
	Publish(context.Context, string, api.UniversalPodObservation) error
}

// Driver observes and reconciles one owned container group. It must prove local
// ownership before effects and return absence only after complete runtime reads.
type Driver interface {
	Reconcile(context.Context, *api.UniversalPod) (api.UniversalPodObservation, error)
}

// Runner has no constructor effects or hidden Task/compiler dependencies.
type Runner struct {
	Access Access
	Driver Driver
	Node   api.UniversalPodNodeReference
}

// Reconcile scans current authorized resources. A missing resource is not a
// cleanup instruction; only an explicitly authorized stopped run permits cleanup.
// One failing group does not prevent reconciliation of other authorized groups.
func (r *Runner) Reconcile(ctx context.Context) error {
	if r.Access == nil || r.Driver == nil || r.Node.NodeUID == "" {
		return fmt.Errorf("node execution requires scoped access, Driver and node identity")
	}
	pods, err := r.Access.List(ctx)
	if err != nil {
		return fmt.Errorf("list authorized UniversalPods: %w", err)
	}
	var failures []error
	for i := range pods {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := r.reconcileOne(ctx, &pods[i]); err != nil {
			failures = append(failures, fmt.Errorf("reconcile UniversalPod %s: %w", pods[i].Name, err))
		}
	}
	return errors.Join(failures...)
}

func (r *Runner) reconcileOne(ctx context.Context, listed *api.UniversalPod) error {
	current, err := r.Access.Get(ctx, listed.Name)
	if err != nil {
		return err
	}
	if err := universalpod.Validate(current); err != nil {
		return err
	}
	if current.UID == "" || current.UID != listed.UID || current.Spec.Node != r.Node {
		return fmt.Errorf("UniversalPod incarnation or node scope changed")
	}
	observation, err := r.Driver.Reconcile(ctx, current.DeepCopy())
	if err != nil {
		// Keep failures separate from terminal/absence evidence. Never publish
		// raw Engine errors, which can contain local paths or sensitive input.
		observation = api.UniversalPodObservation{ObjectUID: string(current.UID), ExecutionID: current.Spec.Execution.ID, Version: current.Spec.Execution.Version, ObservedGeneration: current.Generation, Phase: api.PodPhaseUnknown, Reason: "RuntimeReconcileUnavailable", Message: "Runtime reconciliation failed; inspect node diagnostics"}
		if previous := current.Status.Observation; previous != nil && previous.ObjectUID == string(current.UID) && previous.ExecutionID == current.Spec.Execution.ID && previous.Terminal && !current.Spec.Execution.Stopped {
			return err
		}
		return errors.Join(err, r.Access.Publish(ctx, current.Name, observation))
	}
	return r.Access.Publish(ctx, current.Name, observation)
}
