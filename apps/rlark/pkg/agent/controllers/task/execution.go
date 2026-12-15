package task

import (
	"sort"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination/coordinator"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/host"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
)

func observedRootInstanceNodes(result coordinator.ObserveResult) []string {
	return instanceNodes(result.Instances)
}

// kubernetesWorkloadStatusIntent projects the Workload observation of a full
// reconcile into a fenced compatibility Status intent. The targeted fast
// observation path writes the same fields at the same priority, so the full
// reconcile must also report them; otherwise an observed transition consumed by
// the full path would be discarded and the reported Phase could stay stale
// until an unrelated Runtime event happens to reach the fast path.
func kubernetesWorkloadStatusIntent(result coordinator.ReconcileResult, snapshot coordination.TaskSnapshot) *host.StatusIntent {
	if result.Evaluation.Observation.Phase == "" {
		// An evaluation without a projected Workload Phase carries no observed
		// result to report. Writing the zero value would clear an existing
		// observation instead of leaving it to the next evaluation.
		return nil
	}
	phase, message := string(result.Evaluation.Observation.Phase), result.Evaluation.Observation.Message
	if snapshot.Configuration.Carrier.Type == taskapi.CarrierTypeKubernetesBatchJob {
		for _, operation := range result.Evaluation.Operations {
			if operation.LogicalName == "workload" && (operation.Kind == coordinator.OperationDelete || operation.Kind == coordinator.OperationCreate) {
				// The old Job's terminal condition is not the replacement's result.
				phase, message = string(rlarkv1alpha1.TaskPhasePending), "waiting for BatchJob replacement"
				break
			}
		}
	}
	return &host.StatusIntent{
		ObjectUID:   snapshot.Identity.ObjectUID,
		Generation:  snapshot.Identity.Generation,
		Phase:       phase,
		Message:     message,
		MessageSet:  true,
		Observed:    host.TaskObservation{Nodes: instanceNodes(result.Evaluation.Instances)},
		ObservedSet: true,
		Priority:    host.StatusPriorityWorkload,
	}
}

func instanceNodes(instances agentruntime.InstanceSnapshot) []string {
	nodes := make(map[string]struct{})
	for _, instance := range instances.Instances {
		for _, condition := range instance.Conditions {
			if condition.Source == "kubernetes" && condition.Scope == "node" && condition.Subject != "" {
				nodes[condition.Subject] = struct{}{}
			}
		}
	}
	resultNodes := make([]string, 0, len(nodes))
	for node := range nodes {
		resultNodes = append(resultNodes, node)
	}
	sort.Strings(resultNodes)
	return resultNodes
}
