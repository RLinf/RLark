// Package nodehealth aggregates observed health for a specified set of Nodes.
package nodehealth

import (
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// WorkerSummary counts connection, readiness and scheduling states among the supplied Nodes.
type WorkerSummary struct {
	TotalNodes            int32
	ReadyNodes            int32
	ConnectedNodes        int32
	DegradedNodes         int32
	DisconnectedNodes     int32
	UnschedulableNodes    int32
	DominantFailureReason string
}

func conditionStatus(conditions []metav1.Condition, conditionType string) (metav1.ConditionStatus, string) {
	condition := apimeta.FindStatusCondition(conditions, conditionType)
	if condition == nil {
		return metav1.ConditionUnknown, ""
	}
	return condition.Status, condition.Reason
}

func dominantReason(reasons map[string]int) string {
	var dominant string
	for reason, count := range reasons {
		if count > reasons[dominant] || (count == reasons[dominant] && (dominant == "" || reason < dominant)) {
			dominant = reason
		}
	}
	return dominant
}

// SummarizeWorkers evaluates cluster-agent Node conditions for a set of Workers.
func SummarizeWorkers(nodes []rlarkv1alpha1.Node) WorkerSummary {
	summary := WorkerSummary{}
	failureReasons := map[string]int{}
	for _, node := range nodes {
		summary.TotalNodes++
		connection, _ := conditionStatus(node.Status.Conditions, rlarkv1alpha1.ConditionTypeAgentConnected)
		if connection == metav1.ConditionTrue {
			summary.ConnectedNodes++
		}
		if node.Spec.Unschedulable {
			summary.UnschedulableNodes++
			continue
		}

		connected, connectedReason := conditionStatus(node.Status.Conditions, rlarkv1alpha1.ConditionTypeAgentConnected)
		ready, readyReason := conditionStatus(node.Status.Conditions, rlarkv1alpha1.ConditionTypeReady)
		degraded, degradedReason := conditionStatus(node.Status.Conditions, rlarkv1alpha1.ConditionTypeDegraded)
		if connected == metav1.ConditionTrue && ready == metav1.ConditionTrue {
			summary.ReadyNodes++
			if degraded == metav1.ConditionTrue {
				summary.DegradedNodes++
			}
			continue
		}
		if connected != metav1.ConditionTrue {
			summary.DisconnectedNodes++
			if connectedReason != "" {
				failureReasons[connectedReason]++
			}
			continue
		}
		summary.DegradedNodes++
		if readyReason != "" {
			failureReasons[readyReason]++
		} else if degradedReason != "" {
			failureReasons[degradedReason]++
		} else {
			failureReasons["NodeNotReady"]++
		}
	}
	summary.DominantFailureReason = dominantReason(failureReasons)
	return summary
}

// Apply replaces the Node-derived counters and failure reason in status.
func (summary WorkerSummary) Apply(status *rlarkv1alpha1.ClusterStatus) {
	status.TotalNodes = summary.TotalNodes
	status.OnlineNodes = summary.ReadyNodes
	status.ReadyNodes = summary.ReadyNodes
	status.ConnectedNodes = summary.ConnectedNodes
	status.HealthyServiceNodes = 0
	status.DegradedNodes = summary.DegradedNodes
	status.DisconnectedNodes = summary.DisconnectedNodes
	status.UnschedulableNodes = summary.UnschedulableNodes
	status.DominantFailureReason = summary.DominantFailureReason
}

// Phase returns the execution-health phase when lifecycle operations have not overridden it.
func (summary WorkerSummary) Phase() rlarkv1alpha1.ClusterPhase {
	if summary.ReadyNodes == 0 {
		return rlarkv1alpha1.ClusterOffline
	}
	if summary.ReadyNodes != summary.TotalNodes || summary.DegradedNodes != 0 || summary.DisconnectedNodes != 0 || summary.UnschedulableNodes != 0 {
		return rlarkv1alpha1.ClusterDowngraded
	}
	return rlarkv1alpha1.ClusterOnline
}
