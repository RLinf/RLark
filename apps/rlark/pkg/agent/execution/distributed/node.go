package distributed

import (
	"context"
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/reconcile"
)

// Node is explicitly driven by its owner. It starts no goroutines and has no
// registration/session protocol. The trusted store must not be exposed directly
// to a production node; an authenticated, scoped adapter is required there.
type Node struct {
	access    NodeAccess
	identity  NodeIdentity
	authority Authority
	backend   Backend
	locks     reconcile.KeyedLocks
}

func NewNode(access NodeAccess, identity NodeIdentity, authority Authority, backend Backend) (*Node, error) {
	if err := identity.Validate(); err != nil {
		return nil, err
	}
	if access == nil || authority == nil || backend == nil {
		return nil, fmt.Errorf("node executor requires access, node identity, authority and backend")
	}
	return &Node{access: access, identity: identity, authority: authority, backend: backend}, nil
}

// Reconcile re-reads current state. It never trusts a queued assignment snapshot.
func (n *Node) Reconcile(ctx context.Context, key string) error {
	unlock := n.locks.Lock(key)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	a, err := n.access.Get(ctx, key)
	if err != nil {
		return err
	}
	if err := a.Validate(); err != nil {
		return fault.Wrap(fault.FailedPrecondition, "validate assignment", err)
	}
	if a.NodeIdentity() != n.identity {
		return fault.New(fault.PermissionDenied, "assignment belongs to another node")
	}
	if CleanupConfirmed(a) {
		return nil
	}
	if err := n.authority.Check(ctx, a, a.Stopped); err != nil {
		return err
	}
	o, err := n.backend.Observe(ctx, a)
	if err != nil {
		return err
	}
	o, err = normalizeBackendObservation(a, o)
	if err != nil {
		return err
	}
	terminalObserved := o.Terminal || (a.Observation != nil && a.Observation.Terminal)
	// Recheck immediately before effects. This is cooperative authorization, not
	// an atomic transaction with the backend; backend identity fencing is required.
	current, err := n.access.Get(ctx, key)
	if err != nil {
		return err
	}
	if current.ResourceVersion != a.ResourceVersion || current.Ref.UID != a.Ref.UID {
		return fault.New(fault.Conflict, "assignment changed before execution")
	}
	if err := n.authority.Check(ctx, a, a.Stopped); err != nil {
		return err
	}
	if a.Stopped {
		if !o.Absent {
			if err := n.backend.Delete(ctx, a); err != nil {
				return err
			}
		}
	} else if !o.Terminal && (a.Observation == nil || !a.Observation.Terminal) {
		// Terminal executions are observed, not implicitly restarted. The backend
		// owns the contract for updates and retry of an existing execution.
		if err := n.backend.Ensure(ctx, a); err != nil {
			return err
		}
	}
	o, err = n.backend.Observe(ctx, a)
	if err != nil {
		return err
	}
	o, err = normalizeBackendObservation(a, o)
	if err != nil {
		return err
	}
	if terminalObserved && !a.Stopped {
		o.Terminal = true
	}
	if err := n.authority.Check(ctx, a, a.Stopped); err != nil {
		return err
	}
	o.AssignmentUID, o.Version = a.Ref.UID, a.Version
	return n.access.Publish(ctx, ObservationPublication{Key: a.Key, ExpectedVersion: a.ResourceVersion, AssignmentUID: a.Ref.UID, Version: a.Version, Observation: o})
}

// Backend-local observations may omit the control-plane envelope. Supplied
// identities must match before projection; normalization is not ownership proof.
func normalizeBackendObservation(a Assignment, o Observation) (Observation, error) {
	if (o.AssignmentUID != "" && o.AssignmentUID != a.Ref.UID) || (o.Version != 0 && o.Version != a.Version) {
		return Observation{}, fault.New(fault.Conflict, "backend observation assignment changed")
	}
	if o.Absent && len(o.Instances) != 0 {
		return Observation{}, fault.New(fault.FailedPrecondition, "absent execution contains instances")
	}
	o.Instances = append([]runtime.Instance(nil), o.Instances...)
	seen := make(map[string]struct{}, len(o.Instances))
	for i := range o.Instances {
		instance := &o.Instances[i]
		if instance.Ref.UID == "" {
			return Observation{}, fault.New(fault.FailedPrecondition, "backend instance identity missing")
		}
		if (instance.Task != (runtime.TaskIdentity{}) && instance.Task != a.Task) || (instance.Ref.RuntimeID != "" && instance.Ref.RuntimeID != a.Ref.RuntimeID) || (instance.Ref.Parent != (runtime.ObjectRef{}) && instance.Ref.Parent != a.Ref) {
			return Observation{}, fault.New(fault.Conflict, "backend instance ownership changed")
		}
		if _, duplicate := seen[instance.Ref.UID]; duplicate {
			return Observation{}, fault.New(fault.FailedPrecondition, "duplicate backend instance identity")
		}
		seen[instance.Ref.UID] = struct{}{}
		instance.Task = a.Task
		instance.Ref.RuntimeID, instance.Ref.Parent = a.Ref.RuntimeID, a.Ref
	}
	return o, nil
}
