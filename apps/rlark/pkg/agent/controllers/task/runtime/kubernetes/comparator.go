package kubernetes

import (
	"encoding/json"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesobjects "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
)

// ObjectComparator applies Kubernetes reconcile-profile comparison before the
// Coordinator selects an update operation. It performs no Runtime I/O.
type ObjectComparator struct{ Profiles ProfileRegistry }

// Equal compares only the profile-owned projection when one requires custom
// comparison. Workload delete-and-create compares recorded execution revisions.
func (c ObjectComparator) Equal(current agentruntime.TypedManifest, desired agentruntime.DesiredObject, revision agentruntime.ExecutionRevision) (bool, error) {
	if desired.ReconcileProfile == kubernetesobjects.WorkloadReconcileProfile && desired.UpdateMode == agentruntime.UpdateDeleteAndCreate {
		var object metav1.PartialObjectMetadata
		if err := json.Unmarshal(current.Object, &object); err != nil {
			return false, err
		}
		existing, err := ReadExecutionRevision(&object)
		return err == nil && object.DeletionTimestamp == nil && existing == revision, nil
	}
	if desired.ReconcileProfile == (agentruntime.ObjectKind{}) {
		return semanticJSONEqual(current, desired)
	}
	profiles := c.Profiles
	if profiles.executors == nil {
		profiles = BuiltinProfileRegistry()
	}
	return profiles.Equal(current, desired)
}
