package task

import (
	"context"
	"fmt"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/binding"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination/coordinator"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/environment"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/host"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/plan"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	provider "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime/universalpod"
	adapter "github.com/rlinf/rlark/apps/rlark/pkg/execution/workload/universalpod"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodeplacement"
	unit "github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type universalPodEligibility struct{ runtimeID runtime.ID }

const universalPodClaimantIdentity = "control-plane/Docker"
const universalPodRuntimeAnnotation = "execution.rlark.io/universal-pod-runtime-id"

func isUniversalPodTask(t *api.Task) bool {
	return t.Spec.Runtime.Kind == api.RuntimeKind(adapter.RuntimeDocker) || t.Annotations[host.TaskClaimantAnnotation] == universalPodClaimantIdentity
}

func (e universalPodEligibility) Matches(t *api.Task) bool {
	id := t.Spec.Runtime.Name
	if id == "" {
		id = "docker"
	}
	return t.Spec.Runtime.Kind == api.RuntimeKind(adapter.RuntimeDocker) && runtime.ID(id) == e.runtimeID
}
func (universalPodEligibility) ValidationMessage(t *api.Task) string {
	if t.Spec.Runtime.Kind != api.RuntimeKind(adapter.RuntimeDocker) {
		return "unsupported runtime"
	}
	return ""
}

func decodeUniversalPodTask(t *api.Task) (coordination.TaskSnapshot, error) {
	id := runtime.ID(t.Spec.Runtime.Name)
	if id == "" {
		id = "docker"
	}
	s := coordination.TaskSnapshot{Identity: runtime.TaskIdentity{Logical: runtime.LogicalTaskID{Namespace: t.Namespace, Name: t.Name}, ObjectUID: string(t.UID), Generation: t.Generation}, RuntimeSelector: coordination.RuntimeSelector{ID: id, Kind: adapter.RuntimeDocker}, WorkloadSelector: coordination.WorkloadSelector{Type: string(t.Spec.Workload.Kind), Version: t.Spec.Workload.Version}, CarrierSelector: coordination.CarrierSelector{Type: t.Spec.Workload.Carrier.Type, Version: t.Spec.Workload.Carrier.Version}, Deleting: !t.DeletionTimestamp.IsZero()}
	if s.Deleting || t.Spec.Suspended {
		return s, nil
	}
	if len(t.Spec.Environments) != 0 {
		return s, fmt.Errorf("UniversalPod Environment support is not implemented")
	}
	if len(t.Spec.DrainRequests) != 0 {
		return s, fmt.Errorf("UniversalPod drain operations are not implemented")
	}
	if t.Spec.Workload.Template == nil {
		return s, fmt.Errorf("UniversalPod workload requires a Pod template")
	}
	s.Configuration = coordination.WorkloadConfiguration{Template: *t.Spec.Workload.Template.DeepCopy(), Parameters: append([]byte(nil), t.Spec.Workload.Parameters.Raw...), Carrier: coordination.VersionedConfiguration{Type: t.Spec.Workload.Carrier.Type, Version: t.Spec.Workload.Carrier.Version, Parameters: append([]byte(nil), t.Spec.Workload.Carrier.Parameters.Raw...)}}
	if err := nodeplacement.ApplyNativeSelector(&s.Configuration.Template.Spec, t.Spec.Placement.NodeSelector); err != nil {
		return s, err
	}
	return s, nil
}

type universalPodLifecycle struct{}

func (universalPodLifecycle) BeforeReconcile(_ context.Context, in host.LifecycleInput) (host.LifecycleDecision, error) {
	t, ok := in.External.(*api.Task)
	if !ok {
		return host.LifecycleDecision{}, fmt.Errorf("expected Task lifecycle input")
	}
	if t.Spec.Suspended {
		return host.LifecycleDecision{Action: host.LifecycleCleanup, AfterCleanup: host.LifecycleWait, Reason: "Suspended", Retry: host.RetryDirective{Class: host.RetryInProgress}}, nil
	}
	decision := host.LifecycleDecision{Action: host.LifecycleProceed}
	if t.Status.Phase == "" || t.Status.ObservedGeneration != t.Generation {
		intent := host.IntentForTask(t, api.TaskPhasePending, "Awaiting node runtime observation", nil, host.StatusPriorityLifecycle)
		decision.Status = &intent
	}
	return decision, nil
}
func (universalPodLifecycle) AfterReconcile(context.Context, host.LifecycleInput) (*host.StatusIntent, error) {
	return nil, nil
}

// universalPodBinder preserves the typed execution definition; there is no
// second lowering step into Docker API request data in the control plane.
type universalPodBinder struct{}

func (universalPodBinder) Bind(_ context.Context, req binding.BindRequest) (plan.ExecutablePlan, error) {
	if !req.Plan.Environment.Empty() || len(req.Environment.Bindings) != 0 || len(req.Plan.Processes) != 0 || len(req.Plan.Targets) != 0 || len(req.Plan.Units) != 0 {
		return plan.ExecutablePlan{}, fmt.Errorf("UniversalPod binding capabilities are unsupported")
	}
	p := req.Plan.DeepCopy()
	return plan.ExecutablePlan{Objects: p.Objects, Discovery: p.Discovery, Update: p.Update, Digests: plan.Digests{CompiledHash: p.CompiledHash}}, nil
}

func newUniversalPodHost(ctx context.Context, c client.Client, store unit.Store, id runtime.ID) (*host.Host, error) {
	p, err := provider.New(store, UniversalPodPlacement{Client: c}, id, adapter.RuntimeDocker, time.Now, time.Minute)
	if err != nil {
		return nil, err
	}
	info, err := p.Info(ctx)
	if err != nil {
		return nil, err
	}
	a := &adapter.Adapter{}
	registry, err := host.NewImplementationRegistry(ctx, []host.WorkloadRegistration{{Key: host.ImplementationKey{WorkloadType: adapter.WorkloadType, WorkloadVersion: adapter.Version, RuntimeKind: adapter.RuntimeDocker}, Adapter: a}})
	if err != nil {
		return nil, err
	}
	implementations, ok := registry.(coordinator.WorkloadImplementationSelector)
	if !ok {
		return nil, fmt.Errorf("implementation registry does not expose coordinator selection")
	}
	selector := coordination.RuntimeSelector{ID: id, Kind: adapter.RuntimeDocker}
	defaults, err := unit.NewTemplateDefaults()
	if err != nil {
		return nil, err
	}
	execution := &coordinator.Coordinator{Runtimes: []coordinator.RuntimeRegistration{{Info: info, Provider: p, Comparator: provider.Comparator{Defaults: defaults}}}, Implementations: implementations, Resolver: environment.PassthroughResolver{}, Binder: universalPodBinder{}, PruneTaskCleanupOrphans: true, IndependentCleanupRoots: true}
	bundle := host.Bundle{RuntimeSelector: selector, Decoder: host.TaskDecoderFunc(decodeUniversalPodTask), Executor: host.CoordinatorExecutor{Coordinator: execution, Selector: selector}, Implementations: registry, Lifecycle: universalPodLifecycle{}, Admit: func(ctx context.Context, in host.LifecycleInput) error { return execution.AdmitTask(ctx, in.Snapshot) }}
	bundle.AdmissionRequired = func(in host.LifecycleInput) bool {
		t, ok := in.External.(*api.Task)
		return !ok || !t.Spec.Suspended
	}
	bundle.StatusFromReconcile = func(result coordinator.ReconcileResult, snapshot coordination.TaskSnapshot) *host.StatusIntent {
		o := result.Evaluation.Observation
		return &host.StatusIntent{ObjectUID: snapshot.Identity.ObjectUID, Generation: snapshot.Identity.Generation, Phase: string(o.Phase), MessageSet: true, Message: o.Message, Priority: host.StatusPriorityWorkload, ReasonCode: "UniversalPodObserved"}
	}
	h := &host.Host{Tasks: c, Bundle: bundle, Eligibility: universalPodEligibility{runtimeID: id}, Status: host.KubernetesStatusWriter{Client: c}, Claimant: universalPodClaimantIdentity}
	return h, h.Validate()
}
