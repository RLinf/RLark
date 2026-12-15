package sharedcontrolshim

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"reflect"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
)

// Provider exposes persistent control objects through the existing Runtime
// interface. A control object is not a running backend instance.
type Provider struct {
	store     distributed.Store
	scope     distributed.Scope
	placement Placement
	info      runtime.Info
	now       func() time.Time
	maxAge    time.Duration
}

// Placement resolves an explicitly selected node using trusted scope and
// capability inputs. No scheduler or default-node fallback is implemented.
type Placement interface {
	Node(context.Context, runtime.ApplyRequest) (distributed.NodeIdentity, error)
}

func NewProvider(store distributed.Store, scope distributed.Scope, placement Placement, id runtime.ID, kind runtime.Kind, now func() time.Time, maxAge time.Duration) (*Provider, error) {
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	if store == nil || placement == nil || id == "" || kind == "" || now == nil || maxAge <= 0 {
		return nil, fmt.Errorf("shared execution Provider requires store, placement, identity, clock and positive observation age")
	}
	return &Provider{store: store, scope: scope, placement: placement, info: runtime.Info{ID: id, Kind: kind, Capabilities: []runtime.Capability{runtime.CapabilityCandidateInventory, runtime.CapabilityIndependentTargetIntent}}, now: now, maxAge: maxAge}, nil
}

func (p *Provider) Info(ctx context.Context) (runtime.Info, error) {
	info := p.info
	info.Capabilities = append([]runtime.Capability(nil), info.Capabilities...)
	return info, ctx.Err()
}

func (p *Provider) objectKey(kind runtime.ObjectKind, namespace, name string) string {
	return distributed.AssignmentKey(p.scope, p.info.ID, kind, namespace, name)
}

func refKey(ref runtime.ObjectRef) string { return ref.ID }

func absent(a distributed.Assignment) bool {
	return distributed.CleanupConfirmed(a)
}

func controlObject(a distributed.Assignment) runtime.Object {
	return runtime.Object{Ref: a.Ref, Manifest: a.Desired.Manifest}
}

func owned(a distributed.Assignment, task runtime.TaskIdentity) bool {
	return distributed.OwnedBy(a, task)
}

func (p *Provider) Get(ctx context.Context, ref runtime.ObjectRef) (runtime.Object, error) {
	a, err := p.store.Get(ctx, refKey(ref))
	if err != nil {
		return runtime.Object{}, err
	}
	if a.Scope != p.scope || ref.RuntimeID != p.info.ID || a.Ref != ref {
		return runtime.Object{}, fault.New(fault.Conflict, "control object identity changed")
	}
	if absent(a) {
		return runtime.Object{}, fault.New(fault.NotFound, "execution cleanup confirmed")
	}
	return controlObject(a), nil
}

func (p *Provider) ListManaged(ctx context.Context, task runtime.TaskIdentity) (runtime.ObjectSnapshot, error) {
	records, err := p.store.List(ctx)
	if err != nil {
		return runtime.ObjectSnapshot{}, err
	}
	result := runtime.ObjectSnapshot{}
	for _, a := range records {
		if a.Scope == p.scope && a.Ref.RuntimeID == p.info.ID && owned(a, task) && !absent(a) {
			result.Objects = append(result.Objects, controlObject(a))
		}
	}
	return result, nil
}

func (p *Provider) ListCandidates(ctx context.Context, query runtime.ManagedObjectQuery) (runtime.ObjectSnapshot, error) {
	if err := validateTask(query.Task); err != nil {
		return runtime.ObjectSnapshot{}, err
	}
	result := runtime.ObjectSnapshot{}
	for _, c := range query.Candidates {
		if c.Namespace == "" || c.Name == "" || c.Kind.Version == "" || c.Kind.Kind == "" || len(c.Labels) != 0 {
			return runtime.ObjectSnapshot{}, fault.New(fault.InvalidArgument, "shared execution requires typed namespaced exact inventory")
		}
		if c.Ownership.Scope != runtime.IdentityTaskIncarnation || c.Ownership.OwnerKey != query.Task.ObjectUID || c.Ownership.IncarnationPolicy != runtime.IncarnationOwnershipRequireCanonical || c.Lifecycle != runtime.LifecycleDeleteOnTaskCleanup {
			return runtime.ObjectSnapshot{}, fault.New(fault.FailedPrecondition, "unsupported candidate ownership or lifecycle")
		}
	}
	for _, c := range query.Candidates {
		a, err := p.store.Get(ctx, p.objectKey(c.Kind, c.Namespace, c.Name))
		if apierrors.IsNotFound(err) || fault.Is(err, fault.NotFound) {
			continue
		}
		if err != nil {
			return runtime.ObjectSnapshot{}, err
		}
		if a.Scope != p.scope || a.Ref.RuntimeID != p.info.ID || !owned(a, query.Task) || a.Desired.Ownership != c.Ownership || a.Desired.Lifecycle != c.Lifecycle {
			return runtime.ObjectSnapshot{}, fault.New(fault.Conflict, "candidate ownership changed")
		}
		if !absent(a) {
			result.Objects = append(result.Objects, controlObject(a))
		}
	}
	return result, nil
}

func (p *Provider) Apply(ctx context.Context, req runtime.ApplyRequest) (runtime.ApplyResult, error) {
	if err := req.Task.Logical.Validate(); err != nil {
		return runtime.ApplyResult{}, err
	}
	if req.Task.ObjectUID == "" || req.Task.Generation < 1 {
		return runtime.ApplyResult{}, fault.New(fault.FailedPrecondition, "unsupported execution identity or object capabilities")
	}
	if err := distributed.ValidateDesired(req.Task, req.Desired); err != nil {
		return runtime.ApplyResult{}, fault.Wrap(fault.FailedPrecondition, "validate desired execution", err)
	}
	namespace, name, err := distributed.ManifestIdentity(req.Desired.Manifest)
	if err != nil {
		return runtime.ApplyResult{}, fault.Wrap(fault.InvalidArgument, "decode desired object identity", err)
	}
	node, err := p.placement.Node(ctx, req)
	if err != nil {
		return runtime.ApplyResult{}, err
	}
	if err := node.Validate(); err != nil {
		return runtime.ApplyResult{}, fault.Wrap(fault.FailedPrecondition, "validate explicit node", err)
	}
	if node.Scope != p.scope {
		return runtime.ApplyResult{}, fault.New(fault.PermissionDenied, "placement belongs to another execution scope")
	}
	key := p.objectKey(req.Desired.Kind, namespace, name)
	a, err := p.store.Get(ctx, key)
	create := apierrors.IsNotFound(err) || fault.Is(err, fault.NotFound)
	if err != nil && !create {
		return runtime.ApplyResult{}, err
	}
	if create {
		if req.Current != nil {
			return runtime.ApplyResult{}, fault.New(fault.Conflict, "current execution disappeared")
		}
		uid, err := newUID()
		if err != nil {
			return runtime.ApplyResult{}, err
		}
		a = distributed.Assignment{Key: key, Task: req.Task, Ref: runtime.ObjectRef{RuntimeID: p.info.ID, ID: key, Namespace: namespace, Name: name, UID: uid, LogicalTask: req.Task.Logical}, Scope: node.Scope, NodeID: node.NodeID, NodeUID: node.NodeUID, Version: 1}
	} else {
		if !owned(a, req.Task) || a.Ref.RuntimeID != p.info.ID || a.NodeIdentity() != node || a.Desired.Ownership != req.Desired.Ownership || req.Task.Generation < a.Task.Generation || (req.Current != nil && *req.Current != a.Ref) {
			return runtime.ApplyResult{}, fault.New(fault.Conflict, "execution ownership, node or generation changed")
		}
		if a.Stopped {
			return runtime.ApplyResult{}, fault.New(fault.FailedPrecondition, "stopped execution cannot be restarted implicitly")
		}
		if a.Observation != nil && a.Observation.Terminal && (!reflect.DeepEqual(a.Desired, req.Desired) || a.Revision != req.Revision || a.Task != req.Task) {
			return runtime.ApplyResult{}, fault.New(fault.FailedPrecondition, "terminal execution requires explicit cleanup and new run")
		}
		if reflect.DeepEqual(a.Desired, req.Desired) && a.Revision == req.Revision && a.Task == req.Task {
			return runtime.ApplyResult{Ref: a.Ref, Object: controlObject(a)}, nil
		}
		if req.Desired.UpdateMode != runtime.UpdateApplyInPlace {
			return runtime.ApplyResult{}, fault.New(fault.FailedPrecondition, "execution update requires ApplyInPlace")
		}
		a.Version++
		a.Observation = nil
	}
	a.Task, a.Desired, a.Revision = req.Task, req.Desired, req.Revision
	if create {
		a, err = p.store.Create(ctx, a)
	} else {
		a, err = p.store.Update(ctx, a)
	}
	if err != nil {
		return runtime.ApplyResult{}, err
	}
	return runtime.ApplyResult{Ref: a.Ref, Object: controlObject(a)}, nil
}

func newUID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", fmt.Errorf("create assignment identity: %w", err)
	}
	return hex.EncodeToString(bytes[:]), nil
}

func (p *Provider) Delete(ctx context.Context, req runtime.DeleteRequest) error {
	a, err := p.store.Get(ctx, refKey(req.Ref))
	if apierrors.IsNotFound(err) || fault.Is(err, fault.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if a.Scope != p.scope || req.Ref.RuntimeID != p.info.ID || a.Ref != req.Ref || !owned(a, req.Task) {
		return fault.New(fault.Conflict, "cleanup ownership changed")
	}
	if a.Stopped {
		return nil
	}
	a.Stopped = true
	a.Version++
	a.Observation = nil
	_, err = p.store.Update(ctx, a)
	return err
}

func (p *Provider) ListInstances(ctx context.Context, query runtime.InstanceQuery) (runtime.InstanceSnapshot, error) {
	if err := validateTask(query.Task); err != nil {
		return runtime.InstanceSnapshot{}, err
	}
	if query.Options != nil {
		return runtime.InstanceSnapshot{}, fault.New(fault.FailedPrecondition, "shared execution does not support instance query options")
	}
	result := runtime.InstanceSnapshot{}
	seen := make(map[runtime.ObjectRef]struct{}, len(query.Workloads))
	for _, ref := range query.Workloads {
		if _, duplicate := seen[ref]; duplicate {
			continue
		}
		seen[ref] = struct{}{}
		a, err := p.store.Get(ctx, refKey(ref))
		if err != nil {
			return runtime.InstanceSnapshot{}, err
		}
		if a.Scope != p.scope || ref.RuntimeID != p.info.ID || a.Ref != ref || !owned(a, query.Task) {
			return runtime.InstanceSnapshot{}, fault.New(fault.Conflict, "instance query ownership changed")
		}
		o := a.Observation
		if o == nil || o.Version != a.Version || o.AssignmentUID != a.Ref.UID || o.ReceivedAt.After(p.now()) || p.now().Sub(o.ReceivedAt) > p.maxAge {
			return runtime.InstanceSnapshot{}, fault.New(fault.Unavailable, "execution observation unavailable or stale")
		}
		result.Instances = append(result.Instances, o.Instances...)
	}
	return result, nil
}

func validateTask(task runtime.TaskIdentity) error {
	if err := task.Logical.Validate(); err != nil {
		return fault.Wrap(fault.InvalidArgument, "validate Task identity", err)
	}
	if task.ObjectUID == "" || task.Generation < 1 {
		return fault.New(fault.InvalidArgument, "Task UID and positive generation are required")
	}
	return nil
}
