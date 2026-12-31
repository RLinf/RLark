// Package universalpod implements the execution resource-management interface
// over UniversalPod. It persists intent; it never calls a local workload engine.
package universalpod

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	definition "github.com/rlinf/rlark/apps/rlark/pkg/execution/workload/universalpod"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	unit "github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type Placement interface {
	Node(context.Context, runtime.ApplyRequest) (api.UniversalPodNodeReference, error)
}

// ErrObservationPending distinguishes normal asynchronous delivery from an API
// failure. It never means backend absence or successful workload execution.
var ErrObservationPending = fault.New(fault.Unavailable, "UniversalPod awaits matching node observation")

// Comparator ignores server metadata, binding fields and observations when
// comparing a compiled definition to its persisted resource.
type Comparator struct{ Defaults *unit.TemplateDefaults }

// Equal compares compiled container-group intent. Execution revision metadata is
// not part of this projection; the Provider owns run and version fencing.
func (c Comparator) Equal(current runtime.TypedManifest, desired runtime.DesiredObject, _ runtime.ExecutionRevision) (bool, error) {
	if current.Type != definition.Kind {
		return false, fmt.Errorf("unexpected UniversalPod object kind")
	}
	var pod api.UniversalPod
	if err := json.Unmarshal(current.Object, &pod); err != nil {
		return false, err
	}
	ns, name, def, err := definition.ParseDefinition(desired.Manifest)
	if err != nil {
		return false, err
	}
	actual, err := c.Defaults.Apply(pod.Spec.Template)
	if err != nil {
		return false, err
	}
	expected, err := c.Defaults.Apply(def.Template)
	if err != nil {
		return false, err
	}
	// Replica count belongs to the Task, not the retained group's execution.
	// Keep the generation that produced this template, but reject stale plans.
	owner := pod.Spec.Task
	if owner.Generation < def.Task.Generation {
		owner.Generation = def.Task.Generation
	}
	return pod.Namespace == ns && pod.Name == name && owner == def.Task && pod.Spec.Unit == def.Unit && reflect.DeepEqual(actual, expected), nil
}

type Provider struct {
	store     unit.Store
	placement Placement
	info      runtime.Info
	now       func() time.Time
	maxAge    time.Duration
}

func New(store unit.Store, placement Placement, id runtime.ID, kind runtime.Kind, now func() time.Time, maxAge time.Duration) (*Provider, error) {
	if store == nil || placement == nil || id == "" || kind == "" || now == nil || maxAge <= 0 {
		return nil, fmt.Errorf("UniversalPod Provider requires store, placement, runtime identity, clock and positive observation age")
	}
	return &Provider{store: store, placement: placement, info: runtime.Info{ID: id, Kind: kind, Capabilities: []runtime.Capability{runtime.CapabilityCandidateInventory, runtime.CapabilityIndependentTargetIntent}}, now: now, maxAge: maxAge}, nil
}

var _ runtime.Provider = (*Provider)(nil)
var _ runtime.InventoryProvider = (*Provider)(nil)

func (p *Provider) Info(ctx context.Context) (runtime.Info, error) {
	info := p.info
	info.Capabilities = append([]runtime.Capability(nil), info.Capabilities...)
	return info, ctx.Err()
}

func (p *Provider) ref(pod *api.UniversalPod) runtime.ObjectRef {
	return runtime.ObjectRef{RuntimeID: p.info.ID, ID: pod.Namespace + "/" + pod.Name, Namespace: pod.Namespace, Name: pod.Name, UID: string(pod.UID), LogicalTask: runtime.LogicalTaskID{Namespace: pod.Spec.Task.Namespace, Name: pod.Spec.Task.Name}}
}

func (p *Provider) object(pod *api.UniversalPod) (runtime.Object, error) {
	data, err := json.Marshal(pod)
	if err != nil {
		return runtime.Object{}, err
	}
	return runtime.Object{Ref: p.ref(pod), Manifest: runtime.TypedManifest{Type: definition.Kind, Object: data}}, nil
}

func (p *Provider) owned(pod *api.UniversalPod, task runtime.TaskIdentity) error {
	if err := unit.Validate(pod); err != nil {
		return fault.Wrap(fault.Conflict, "invalid UniversalPod ownership", err)
	}
	if pod.Spec.Task.Namespace != task.Logical.Namespace || pod.Spec.Task.Name != task.Logical.Name || pod.Spec.Task.UID != task.ObjectUID || pod.Spec.Runtime.ID != string(p.info.ID) || pod.Spec.Runtime.Kind != api.RuntimeKind(p.info.Kind) {
		return fault.New(fault.Conflict, "UniversalPod owner or runtime changed")
	}
	return nil
}

func validTask(task runtime.TaskIdentity) error {
	if err := task.Logical.Validate(); err != nil {
		return err
	}
	if task.ObjectUID == "" || task.Generation < 1 {
		return fault.New(fault.InvalidArgument, "Task UID and positive generation required")
	}
	return nil
}

func (p *Provider) read(ctx context.Context, ref runtime.ObjectRef) (*api.UniversalPod, error) {
	pod, err := p.store.Get(ctx, ref.Namespace, ref.Name)
	if err != nil {
		return nil, err
	}
	if p.ref(pod) != ref {
		return nil, fault.New(fault.Conflict, "UniversalPod incarnation changed")
	}
	return pod, nil
}

func (p *Provider) Get(ctx context.Context, ref runtime.ObjectRef) (runtime.Object, error) {
	pod, err := p.read(ctx, ref)
	if err != nil {
		return runtime.Object{}, err
	}
	return p.object(pod)
}

func (p *Provider) ListManaged(ctx context.Context, task runtime.TaskIdentity) (runtime.ObjectSnapshot, error) {
	if err := validTask(task); err != nil {
		return runtime.ObjectSnapshot{}, err
	}
	pods, err := p.store.List(ctx, task.Logical.Namespace)
	if err != nil {
		return runtime.ObjectSnapshot{}, err
	}
	result := runtime.ObjectSnapshot{}
	for i := range pods {
		pod := &pods[i]
		if pod.Spec.Task.UID != task.ObjectUID || pod.Spec.Task.Name != task.Logical.Name || pod.Spec.Runtime.ID != string(p.info.ID) {
			continue
		}
		if err := p.owned(pod, task); err != nil {
			return runtime.ObjectSnapshot{}, err
		}
		o, err := p.object(pod)
		if err != nil {
			return runtime.ObjectSnapshot{}, err
		}
		result.Objects = append(result.Objects, o)
	}
	return result, nil
}

func (p *Provider) ListCandidates(ctx context.Context, q runtime.ManagedObjectQuery) (runtime.ObjectSnapshot, error) {
	if err := validTask(q.Task); err != nil {
		return runtime.ObjectSnapshot{}, err
	}
	result := runtime.ObjectSnapshot{}
	allowed := make(map[string]bool, len(q.Candidates))
	for _, c := range q.Candidates {
		if c.Kind != definition.Kind || c.Namespace != q.Task.Logical.Namespace || c.Name == "" || len(c.Labels) != 0 ||
			c.Ownership != (runtime.ResourceOwnership{Scope: runtime.IdentityTaskIncarnation, OwnerKey: q.Task.ObjectUID}) || c.Lifecycle != runtime.LifecycleDeleteOnTaskCleanup {
			return runtime.ObjectSnapshot{}, fault.New(fault.InvalidArgument, "unsupported UniversalPod inventory candidate")
		}
		allowed[c.Name] = true
	}
	pods, err := p.store.List(ctx, q.Task.Logical.Namespace)
	if err != nil {
		return runtime.ObjectSnapshot{}, err
	}
	for i := range pods {
		pod := &pods[i]
		if !allowed[pod.Name] {
			continue
		}
		if err := p.owned(pod, q.Task); err != nil {
			return runtime.ObjectSnapshot{}, err
		}
		o, err := p.object(pod)
		if err != nil {
			return runtime.ObjectSnapshot{}, err
		}
		result.Objects = append(result.Objects, o)
	}
	return result, nil
}

func newRunID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", fmt.Errorf("generate UniversalPod run identity: %w", err)
	}
	return hex.EncodeToString(bytes[:]), nil
}

func (p *Provider) Apply(ctx context.Context, req runtime.ApplyRequest) (runtime.ApplyResult, error) {
	if err := validTask(req.Task); err != nil {
		return runtime.ApplyResult{}, err
	}
	d := req.Desired
	if d.Kind != definition.Kind || d.Manifest.Type != definition.Kind || d.Ownership != (runtime.ResourceOwnership{Scope: runtime.IdentityTaskIncarnation, OwnerKey: req.Task.ObjectUID}) ||
		d.Lifecycle != runtime.LifecycleDeleteOnTaskCleanup || d.UpdateMode != runtime.UpdateApplyInPlace || len(d.OwnedFields) != 0 || len(d.Units) != 0 || d.ReconcileProfile != (runtime.ObjectKind{}) {
		return runtime.ApplyResult{}, fault.New(fault.InvalidArgument, "unsupported UniversalPod desired object contract")
	}
	ns, name, def, err := definition.ParseDefinition(d.Manifest)
	if err != nil {
		return runtime.ApplyResult{}, err
	}
	if ns != req.Task.Logical.Namespace || def.Task != (api.UniversalPodTaskReference{Namespace: req.Task.Logical.Namespace, Name: req.Task.Logical.Name, UID: req.Task.ObjectUID, Generation: req.Task.Generation}) || def.Unit != d.LogicalName {
		return runtime.ApplyResult{}, fault.New(fault.InvalidArgument, "UniversalPod definition does not match Task identity")
	}
	if req.Revision.RuntimeID != p.info.ID || req.Revision.RuntimeKind != p.info.Kind || req.Revision.WorkloadType == "" || req.Revision.WorkloadVersion == "" {
		return runtime.ApplyResult{}, fault.New(fault.InvalidArgument, "UniversalPod execution revision mismatch")
	}
	node, err := p.placement.Node(ctx, req)
	if err != nil {
		return runtime.ApplyResult{}, err
	}
	pod, err := p.store.Get(ctx, ns, name)
	create := apierrors.IsNotFound(err) || fault.Is(err, fault.NotFound)
	if err != nil && !create {
		return runtime.ApplyResult{}, err
	}
	if create {
		if req.Current != nil {
			return runtime.ApplyResult{}, fault.New(fault.Conflict, "current UniversalPod disappeared")
		}
		id, err := newRunID()
		if err != nil {
			return runtime.ApplyResult{}, err
		}
		controller, block := true, true
		pod = &api.UniversalPod{TypeMeta: metav1.TypeMeta{APIVersion: api.GroupVersion.String(), Kind: "UniversalPod"}, ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Finalizers: []string{unit.CleanupFinalizer}, OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Task", Name: req.Task.Logical.Name, UID: types.UID(req.Task.ObjectUID), Controller: &controller, BlockOwnerDeletion: &block}}}, Spec: api.UniversalPodSpec{Execution: api.UniversalPodExecution{ID: id, Version: 1}}}
	} else {
		if err := p.owned(pod, req.Task); err != nil {
			return runtime.ApplyResult{}, err
		}
		if (req.Current != nil && p.ref(pod) != *req.Current) || pod.Spec.Node != node || pod.Spec.Task.Generation > req.Task.Generation {
			return runtime.ApplyResult{}, fault.New(fault.Conflict, "UniversalPod binding or generation changed")
		}
		if pod.Spec.Execution.Stopped || !pod.DeletionTimestamp.IsZero() {
			return runtime.ApplyResult{}, fault.New(fault.FailedPrecondition, "stopped or deleting UniversalPod cannot be implicitly restarted")
		}
	}
	next := pod.DeepCopy()
	next.Spec.Task = def.Task
	next.Spec.Unit = def.Unit
	next.Spec.Template = *def.Template.DeepCopy()
	next.Spec.Node = node
	next.Spec.Runtime = api.UniversalPodRuntimeReference{ID: string(p.info.ID), Kind: api.RuntimeKind(p.info.Kind), Workload: req.Revision.WorkloadType, Version: req.Revision.WorkloadVersion, Compiled: req.Revision.CompiledDigest, Executable: req.Revision.ExecutableDigest, Binding: req.Revision.BindingRevision}
	if err := unit.Validate(next); err != nil {
		return runtime.ApplyResult{}, err
	}
	if create {
		tenant.SetIdentity(next, node.TenantID, "", "")
		pod, err = p.store.Create(ctx, next)
	} else if !reflect.DeepEqual(pod.Spec, next.Spec) {
		next.Spec.Execution.Version++
		if err := unit.ValidateTransition(pod, next); err != nil {
			return runtime.ApplyResult{}, err
		}
		pod, err = p.store.Update(ctx, next)
	}
	if err != nil {
		return runtime.ApplyResult{}, err
	}
	o, err := p.object(pod)
	return runtime.ApplyResult{Ref: o.Ref, Object: o}, err
}

// Delete requests resource deletion. The node cleanup finalizer keeps the
// resource observable until the backend's actual absence is confirmed.
func (p *Provider) Delete(ctx context.Context, req runtime.DeleteRequest) error {
	pod, err := p.read(ctx, req.Ref)
	if apierrors.IsNotFound(err) || fault.Is(err, fault.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := p.owned(pod, req.Task); err != nil {
		return err
	}
	if !pod.Spec.Execution.Stopped {
		next := pod.DeepCopy()
		next.Spec.Execution.Stopped = true
		next.Spec.Execution.Version++
		pod, err = p.store.Update(ctx, next)
		if err != nil {
			return err
		}
	}
	if !pod.DeletionTimestamp.IsZero() {
		return nil
	}
	return p.store.Delete(ctx, pod)
}

// ListInstances returns one aggregate instance per UniversalPod. Containers are
// members of that instance, not extra Task replicas.
func (p *Provider) ListInstances(ctx context.Context, q runtime.InstanceQuery) (runtime.InstanceSnapshot, error) {
	if err := validTask(q.Task); err != nil {
		return runtime.InstanceSnapshot{}, err
	}
	if q.Options != nil {
		return runtime.InstanceSnapshot{}, fault.New(fault.InvalidArgument, "UniversalPod instance options unsupported")
	}
	result := runtime.InstanceSnapshot{}
	seen := map[string]bool{}
	for _, ref := range q.Workloads {
		if seen[ref.ID] {
			continue
		}
		seen[ref.ID] = true
		pod, err := p.read(ctx, ref)
		if err != nil {
			return runtime.InstanceSnapshot{}, err
		}
		if err := p.owned(pod, q.Task); err != nil {
			return runtime.InstanceSnapshot{}, err
		}
		if !unit.CurrentObservation(pod) {
			return runtime.InstanceSnapshot{}, ErrObservationPending
		}
		o := pod.Status.Observation
		now := p.now()
		if !unit.CleanupConfirmed(pod) && (o.ReceivedAt.After(now) || now.Sub(o.ReceivedAt.Time) > p.maxAge) {
			return runtime.InstanceSnapshot{}, ErrObservationPending
		}
		if o.Absent {
			continue
		}
		conditions := make([]runtime.InstanceCondition, 0, len(o.Members))
		for _, m := range o.Members {
			conditions = append(conditions, runtime.InstanceCondition{Source: "UniversalPodMember", Scope: m.Role, Subject: m.Name, Reason: m.Reason, Message: strings.TrimSpace(string(m.Phase) + " " + m.Message)})
		}
		result.Instances = append(result.Instances, runtime.Instance{Ref: runtime.InstanceRef{RuntimeID: p.info.ID, ID: ref.ID, UID: pod.Spec.Execution.ID, Parent: ref}, Task: q.Task, Name: pod.Spec.Unit, Phase: runtime.InstancePhase(o.Phase), Reason: o.Reason, Message: o.Message, Conditions: conditions})
	}
	return result, nil
}
