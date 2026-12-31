package universalpod

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/plan"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/workload"
)

const (
	WorkloadType               = "rlinf.io/universal-pod"
	Version                    = "v1"
	CarrierType                = "rlinf.io/universal-pod"
	RuntimeDocker runtime.Kind = "Docker"
	MaxReplicas   int32        = 1000
)

type Adapter struct{}

var _ workload.Adapter = (*Adapter)(nil)
var _ workload.InventoryAdapter = (*Adapter)(nil)

func unitName(uid string, index int32) string {
	hash := sha256.Sum256([]byte(uid + "/" + strconv.FormatInt(int64(index), 10)))
	return "upod-" + hex.EncodeToString(hash[:16])
}

// Inventory enumerates the contract's bounded replica identity space, not the
// current desired replica count. Scale-down and deletion therefore retain exact
// cleanup authority even after Task parameters change or become invalid.
func (*Adapter) Inventory(_ context.Context, req workload.InventoryRequest) (workload.Inventory, error) {
	if req.Runtime.Kind != RuntimeDocker || req.Task.ObjectUID == "" || req.Task.Logical.Namespace == "" {
		return workload.Inventory{}, fmt.Errorf("invalid UniversalPod inventory identity")
	}
	if req.Carrier.Type != CarrierType || req.Carrier.Version != Version {
		return workload.Inventory{}, fmt.Errorf("unsupported UniversalPod inventory carrier")
	}
	result := workload.Inventory{}
	for i := int32(0); i < MaxReplicas; i++ {
		result.Candidates = append(result.Candidates, runtime.ObjectCandidate{Kind: Kind, Namespace: req.Task.Logical.Namespace, Name: unitName(req.Task.ObjectUID, i), Ownership: runtime.ResourceOwnership{Scope: runtime.IdentityTaskIncarnation, OwnerKey: req.Task.ObjectUID}, Lifecycle: runtime.LifecycleDeleteOnTaskCleanup})
	}
	return result, nil
}

func (*Adapter) Info(context.Context) (workload.TypeInfo, error) {
	return workload.TypeInfo{ID: WorkloadType, Version: Version, SupportedRuntimeKinds: []runtime.Kind{RuntimeDocker}, Configuration: workload.ConfigurationContract{Version: Version}, Capabilities: []runtime.Capability{runtime.CapabilityWorkloadInventory}}, nil
}

// Compile expands replicas into independently identified, single-node groups.
// It preserves the entire container group; Docker API lowering is not performed
// here. Unsupported runtime fields are validated by the runtime contract.
func (*Adapter) Compile(ctx context.Context, req workload.CompileRequest) (plan.Plan, error) {
	if err := ctx.Err(); err != nil {
		return plan.Plan{}, err
	}
	t := req.Task
	if req.Runtime.Kind != RuntimeDocker || t.WorkloadSelector.Type != WorkloadType || t.WorkloadSelector.Version != Version {
		return plan.Plan{}, fmt.Errorf("unsupported UniversalPod workload/runtime selection")
	}
	if err := t.Identity.Logical.Validate(); err != nil {
		return plan.Plan{}, err
	}
	if t.Identity.ObjectUID == "" || t.Identity.Generation < 1 {
		return plan.Plan{}, fmt.Errorf("task incarnation and positive generation required")
	}
	if !t.Environment.Empty() || len(t.LocalEnvironments) != 0 {
		return plan.Plan{}, fmt.Errorf("UniversalPod Environment support is not implemented")
	}
	if len(t.Configuration.Parameters) != 0 {
		var parameters map[string]json.RawMessage
		if err := json.Unmarshal(t.Configuration.Parameters, &parameters); err != nil {
			return plan.Plan{}, fmt.Errorf("decode UniversalPod workload parameters: %w", err)
		}
		if len(parameters) != 0 {
			return plan.Plan{}, fmt.Errorf("UniversalPod workload parameters are unsupported")
		}
	}
	c := t.Configuration.Carrier
	if c.Type != CarrierType || c.Version != Version || t.CarrierSelector.Type != c.Type || t.CarrierSelector.Version != c.Version {
		return plan.Plan{}, fmt.Errorf("unsupported UniversalPod carrier")
	}
	var parameters struct {
		Replicas *int32 `json:"replicas"`
	}
	d := json.NewDecoder(bytes.NewReader(c.Parameters))
	d.DisallowUnknownFields()
	if err := d.Decode(&parameters); err != nil {
		return plan.Plan{}, fmt.Errorf("decode UniversalPod replicas: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return plan.Plan{}, fmt.Errorf("carrier requires exactly one JSON object")
	}
	if parameters.Replicas == nil || *parameters.Replicas < 0 || *parameters.Replicas > MaxReplicas {
		return plan.Plan{}, fmt.Errorf("replicas must be explicitly specified between 0 and 1000")
	}
	if len(t.Configuration.Template.Spec.Containers) == 0 {
		return plan.Plan{}, fmt.Errorf("UniversalPod requires at least one container")
	}
	seen := map[string]bool{}
	for _, container := range t.Configuration.Template.Spec.Containers {
		if container.Name == "" || container.Image == "" || seen[container.Name] {
			return plan.Plan{}, fmt.Errorf("containers require unique names and nonempty images")
		}
		seen[container.Name] = true
	}
	result := plan.Plan{AdapterID: WorkloadType, AdapterVersion: Version}
	for i := int32(0); i < *parameters.Replicas; i++ {
		index := strconv.FormatInt(int64(i), 10)
		name := unitName(t.Identity.ObjectUID, i)
		def := Definition{Task: api.UniversalPodTaskReference{Namespace: t.Identity.Logical.Namespace, Name: t.Identity.Logical.Name, UID: t.Identity.ObjectUID, Generation: t.Identity.Generation}, Unit: "replica-" + index, Template: *t.Configuration.Template.DeepCopy()}
		result.Objects = append(result.Objects, Desired(def, t.Identity.Logical.Namespace, name))
		result.Discovery.Roots = append(result.Discovery.Roots, def.Unit)
	}
	data, err := json.Marshal(result.Objects)
	if err != nil {
		return plan.Plan{}, err
	}
	hash := sha256.Sum256(data)
	result.CompiledHash = hex.EncodeToString(hash[:])
	return result, nil
}

func (*Adapter) Observe(_ context.Context, req workload.ObserveRequest) (workload.Observation, error) {
	if len(req.Plan.Objects) == 0 {
		return workload.Observation{Phase: workload.Phase(api.TaskPhaseStopped), Reason: "NoReplicas"}, nil
	}
	if len(req.Instances.Instances) != len(req.Plan.Objects) {
		return workload.Observation{Phase: workload.Phase(api.TaskPhasePending), Reason: "AwaitingRuntimeObservation"}, nil
	}
	allSucceeded, allRunning := true, true
	var blocked *workload.Observation
	for _, instance := range req.Instances.Instances {
		if instance.Phase == runtime.InstancePhase(api.TaskPhaseFailed) {
			return workload.Observation{Phase: workload.Phase(api.TaskPhaseFailed), Reason: instance.Reason, Message: instance.Message}, nil
		}
		if blocked == nil && (instance.Reason == "TerminalConfigurationConflict" || instance.Phase == runtime.InstancePhase(api.PodPhaseUnknown)) {
			blocked = &workload.Observation{Phase: workload.Phase(api.TaskPhasePending), Reason: instance.Reason, Message: instance.Message}
		}
		allSucceeded = allSucceeded && instance.Phase == runtime.InstancePhase(api.TaskPhaseSucceeded)
		allRunning = allRunning && instance.Phase == runtime.InstancePhase(api.TaskPhaseRunning)
	}
	if blocked != nil {
		return *blocked, nil
	}
	if allSucceeded {
		return workload.Observation{Phase: workload.Phase(api.TaskPhaseSucceeded), Reason: "AllGroupsSucceeded"}, nil
	}
	if allRunning {
		return workload.Observation{Phase: workload.Phase(api.TaskPhaseRunning), Reason: "AllGroupsRunning"}, nil
	}
	return workload.Observation{Phase: workload.Phase(api.TaskPhasePending), Reason: "AwaitingRuntimeObservation"}, nil
}
