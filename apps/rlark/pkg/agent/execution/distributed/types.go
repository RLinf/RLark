// Package distributed defines internal node-bound execution contracts and
// reconciliation. It has no storage, authentication or Runtime registration.
package distributed

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
)

// Assignment is one persistent, node-bound control object. Version changes for
// desired-state changes; ResourceVersion fences every store mutation. Neither
// version grants permission to adopt a backend object.
type Assignment struct {
	Key             string                    `json:"key"`
	ResourceVersion string                    `json:"-"`
	Task            runtime.TaskIdentity      `json:"task"`
	Ref             runtime.ObjectRef         `json:"ref"`
	NodeID          string                    `json:"nodeID"`
	Scope           Scope                     `json:"scope"`
	NodeUID         string                    `json:"nodeUID"`
	Version         int64                     `json:"version"`
	Desired         runtime.DesiredObject     `json:"desired"`
	Revision        runtime.ExecutionRevision `json:"revision"`
	Stopped         bool                      `json:"stopped"`
	Observation     *Observation              `json:"observation,omitempty"`
	RunOperation    *RunOperation             `json:"runOperation,omitempty"`
	Compacted       bool                      `json:"compacted,omitempty"`
}

// RunOperation records an explicit new-run operation and its predecessor. The
// operation is committed atomically with the new target, not as an Apply flag.
type RunOperation struct {
	ID            string `json:"id"`
	PreviousUID   string `json:"previousUID"`
	RequestDigest string `json:"requestDigest"`
}

// Observation is a complete backend observation for one assignment version.
// Absence is authoritative only after the node has processed a stopped target.
type Observation struct {
	AssignmentUID string             `json:"assignmentUID"`
	Version       int64              `json:"version"`
	Instances     []runtime.Instance `json:"instances"`
	Absent        bool               `json:"absent"`
	ReceivedAt    time.Time          `json:"receivedAt"`
	Terminal      bool               `json:"terminal,omitempty"`
}

// Store is a trusted control-plane dependency, not a node-facing API. Updates
// must compare both the record incarnation and its ResourceVersion. Lists are
// complete or fail. Implementations must return independent copies.
type Store interface {
	Get(context.Context, string) (Assignment, error)
	List(context.Context) ([]Assignment, error)
	Create(context.Context, Assignment) (Assignment, error)
	Update(context.Context, Assignment) (Assignment, error)
}

// Authority checks a trusted node instance's current execution or cleanup
// permission. Check is repeated before effects and result publication; it is
// not remote backend fencing. Production identity/session adapters are external.
type Authority interface {
	Check(context.Context, Assignment, bool) error
}

// Backend operates only on identity-proven local objects. Ensure must be
// idempotent after lost responses; Delete confirms absence through Observe.
// Implementations enforce local instance exclusion and reject foreign objects.
// No Kubernetes Task API, claim or Status writes belong in this interface.
type Backend interface {
	Observe(context.Context, Assignment) (Observation, error)
	Ensure(context.Context, Assignment) error
	Delete(context.Context, Assignment) error
}

// CleanupConfirmed requires a stopped target and an identity-matching absence
// observation. Unlike health, completed cleanup is a durable fact, not a heartbeat.
func CleanupConfirmed(a Assignment) bool {
	return a.Stopped && a.Observation != nil && a.Observation.Absent && len(a.Observation.Instances) == 0 && a.Observation.AssignmentUID == a.Ref.UID && a.Observation.Version == a.Version
}

// OwnedBy checks Task incarnation and logical scope, not display names alone.
func OwnedBy(a Assignment, task runtime.TaskIdentity) bool {
	return a.Task.ObjectUID == task.ObjectUID && a.Task.Logical == task.Logical
}

// Validate checks the persisted identity and observation envelope. Payloads
// remain typed Runtime manifests; backend validation belongs to its implementation.
func (a Assignment) Validate() error {
	if a.Compacted && !CleanupConfirmed(a) {
		return fmt.Errorf("compacted assignment requires confirmed cleanup")
	}
	if a.Compacted && !reflect.DeepEqual(a.Desired, CompactDesired(a)) {
		return fmt.Errorf("noncanonical compact tombstone")
	}
	if a.RunOperation != nil && (a.RunOperation.ID == "" || a.RunOperation.PreviousUID == "" || a.RunOperation.PreviousUID == a.Ref.UID || a.RunOperation.RequestDigest == "") {
		return fmt.Errorf("invalid new-run operation")
	}
	if err := a.NodeIdentity().Validate(); err != nil {
		return err
	}
	if err := a.Task.Logical.Validate(); err != nil {
		return err
	}
	if a.Key == "" || a.Ref.ID != a.Key || a.Ref.RuntimeID == "" || a.Ref.UID == "" || a.Ref.Name == "" || a.Ref.Namespace == "" || a.NodeID == "" || a.Version < 1 || a.Task.ObjectUID == "" || a.Task.Generation < 1 || a.Ref.LogicalTask != a.Task.Logical {
		return fmt.Errorf("invalid assignment identity")
	}
	if err := ValidateDesired(a.Task, a.Desired); err != nil {
		return err
	}
	namespace, name, err := ManifestIdentity(a.Desired.Manifest)
	if err != nil {
		return err
	}
	key := AssignmentKey(a.Scope, a.Ref.RuntimeID, a.Desired.Kind, namespace, name)
	if namespace != a.Ref.Namespace || name != a.Ref.Name || key != a.Key {
		return fmt.Errorf("assignment manifest identity changed")
	}
	if o := a.Observation; o != nil {
		if o.AssignmentUID != a.Ref.UID || o.Version != a.Version || o.ReceivedAt.IsZero() || (o.Absent && len(o.Instances) != 0) {
			return fmt.Errorf("invalid assignment observation")
		}
		seen := make(map[string]struct{}, len(o.Instances))
		for _, instance := range o.Instances {
			if instance.Ref.UID == "" || instance.Ref.RuntimeID != a.Ref.RuntimeID || instance.Ref.Parent != a.Ref || instance.Task != a.Task {
				return fmt.Errorf("invalid backend instance identity")
			}
			if _, duplicate := seen[instance.Ref.UID]; duplicate {
				return fmt.Errorf("duplicate backend instance identity")
			}
			seen[instance.Ref.UID] = struct{}{}
		}
	}
	return nil
}

func (a Assignment) NodeIdentity() NodeIdentity {
	return NodeIdentity{Scope: a.Scope, NodeID: a.NodeID, NodeUID: a.NodeUID}
}

// ManifestIdentity reads the required namespaced object identity without
// interpreting backend-specific payload fields.
func ManifestIdentity(manifest runtime.TypedManifest) (string, string, error) {
	var object struct {
		Metadata struct{ Namespace, Name string }
	}
	if err := json.Unmarshal(manifest.Object, &object); err != nil {
		return "", "", fmt.Errorf("decode assignment manifest: %w", err)
	}
	if object.Metadata.Namespace == "" || object.Metadata.Name == "" {
		return "", "", fmt.Errorf("assignment manifest requires namespace and name")
	}
	return object.Metadata.Namespace, object.Metadata.Name, nil
}

// ValidateDesired is the supported shared-control capability boundary, applied
// both before Provider writes and when reading persisted assignments.
func ValidateDesired(task runtime.TaskIdentity, desired runtime.DesiredObject) error {
	if desired.Ownership.Scope != runtime.IdentityTaskIncarnation || desired.Ownership.OwnerKey != task.ObjectUID || desired.Ownership.IncarnationPolicy != runtime.IncarnationOwnershipRequireCanonical || desired.Lifecycle != runtime.LifecycleDeleteOnTaskCleanup {
		return fmt.Errorf("unsupported assignment ownership or lifecycle")
	}
	if desired.UpdateMode != runtime.UpdateApplyInPlace || len(desired.Units) != 0 || len(desired.OwnedFields) != 0 || desired.ReconcileProfile != (runtime.ObjectKind{}) {
		return fmt.Errorf("unsupported assignment capabilities")
	}
	if desired.LogicalName == "" || desired.Kind.Version == "" || desired.Kind.Kind == "" || desired.Kind != desired.Manifest.Type {
		return fmt.Errorf("invalid typed assignment object")
	}
	return nil
}

// ValidateTransition separates observation publication from target mutation.
// Store resourceVersion CAS is still required after validating this transition.
func ValidateTransition(current, next Assignment) error {
	if err := next.Validate(); err != nil {
		return err
	}
	if current.Key != next.Key || current.NodeIdentity() != next.NodeIdentity() || !OwnedBy(next, current.Task) || current.Ref.ID != next.Ref.ID || current.Ref.RuntimeID != next.Ref.RuntimeID || current.Ref.Namespace != next.Ref.Namespace || current.Ref.Name != next.Ref.Name || next.Version < current.Version || next.Task.Generation < current.Task.Generation {
		return fmt.Errorf("immutable assignment identity changed")
	}
	if next.Ref.UID != current.Ref.UID {
		if !CleanupConfirmed(current) || next.Stopped || next.Compacted || next.Observation != nil || next.Version != current.Version+1 || next.Task.Generation <= current.Task.Generation || next.RunOperation == nil || next.RunOperation.PreviousUID != current.Ref.UID {
			return fmt.Errorf("new assignment requires explicit operation after cleanup and newer generation")
		}
		return nil
	}
	if !reflect.DeepEqual(current.RunOperation, next.RunOperation) {
		return fmt.Errorf("run operation is immutable within an assignment")
	}
	if current.Compacted {
		if !reflect.DeepEqual(current.Desired, next.Desired) || !next.Compacted || !reflect.DeepEqual(current.Observation, next.Observation) || next.Version != current.Version || next.Task != current.Task || next.Revision != current.Revision || !next.Stopped {
			return fmt.Errorf("compacted tombstone is immutable")
		}
		return nil
	}
	if next.Compacted {
		if !CleanupConfirmed(current) || next.Version != current.Version || next.Task != current.Task || next.Revision != current.Revision || !next.Stopped || !reflect.DeepEqual(current.Observation, next.Observation) || !reflect.DeepEqual(next.Desired, CompactDesired(current)) {
			return fmt.Errorf("invalid tombstone compaction")
		}
		return nil
	}
	if current.Observation != nil && current.Observation.Terminal && !current.Stopped && !next.Stopped && (next.Version != current.Version || !reflect.DeepEqual(current.Desired, next.Desired)) {
		return fmt.Errorf("terminal execution requires cleanup before another target")
	}
	if current.Observation != nil && current.Observation.Terminal && next.Version == current.Version && (next.Observation == nil || !next.Observation.Terminal) {
		return fmt.Errorf("terminal evidence cannot be forgotten")
	}
	if next.Version == current.Version {
		if next.Ref != current.Ref || next.Task != current.Task || next.Stopped != current.Stopped || next.Revision != current.Revision || !reflect.DeepEqual(next.Desired, current.Desired) {
			return fmt.Errorf("target mutation requires a new assignment version")
		}
	} else if next.Observation != nil {
		return fmt.Errorf("new target version cannot carry an old observation")
	}
	if current.Stopped && !next.Stopped && current.Ref.UID == next.Ref.UID {
		return fmt.Errorf("stopped assignment cannot restart under its old identity")
	}
	return nil
}

// CompactDesired discards payload and optional metadata but retains the typed
// candidate identity and ownership needed to reject stale Apply/adoption.
func CompactDesired(a Assignment) runtime.DesiredObject {
	d := runtime.DesiredObject{LogicalName: a.Desired.LogicalName, Kind: a.Desired.Kind, Ownership: a.Desired.Ownership, Lifecycle: a.Desired.Lifecycle, UpdateMode: a.Desired.UpdateMode}
	data, _ := json.Marshal(map[string]any{"metadata": map[string]string{"namespace": a.Ref.Namespace, "name": a.Ref.Name}})
	d.Manifest = runtime.TypedManifest{Type: d.Kind, Object: data}
	return d
}
