package nodehealth

import (
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/controller"
	shared "github.com/rlinf/rlark/apps/rlark/pkg/reconcile"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"time"
)

// NodeServiceHealth trusts only fresh, session-bound observations on Nodes
// owned by this Cluster instance. Runtime is not used to infer management mode.
func NodeServiceHealth(cluster *v1alpha1.Cluster, node *v1alpha1.Node, lease *coordinationv1.Lease, now time.Time) (connected, healthy bool) {
	if !node.DeletionTimestamp.IsZero() || tenant.IDOf(node) != tenant.IDOf(cluster) || len(node.OwnerReferences) != 1 || cluster.UID == "" {
		return false, false
	}
	owner := node.OwnerReferences[0]
	if owner.APIVersion != v1alpha1.GroupVersion.String() || owner.Kind != "Cluster" || owner.Name != cluster.Name || owner.UID != cluster.UID {
		return false, false
	}
	if node.Spec.Runtime.Type != v1alpha1.AgentTypeDocker && node.Spec.Runtime.Type != v1alpha1.AgentTypeRaw {
		return false, false
	}
	if lease == nil || !lease.DeletionTimestamp.IsZero() || len(lease.OwnerReferences) != 1 || node.UID == "" || lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity == "" || *lease.Spec.HolderIdentity != node.Status.NodeServiceSessionID {
		return false, false
	}
	leaseOwner := lease.OwnerReferences[0]
	if leaseOwner.APIVersion != v1alpha1.GroupVersion.String() || leaseOwner.Kind != "Node" || leaseOwner.Name != node.Name || leaseOwner.UID != node.UID {
		return false, false
	}
	if lease.Spec.RenewTime == nil || lease.Spec.RenewTime.After(now) {
		return false, false
	}
	heartbeat := controller.ObserveLeaseHeartbeat(lease, nil, now, shared.HeartbeatTimeouts{})
	if heartbeat.Expired() {
		return false, false
	}
	observation := node.Status.AgentService
	if observation == nil || observation.SessionID != node.Status.NodeServiceSessionID || observation.ReceivedAt.After(now) || now.Sub(observation.ReceivedAt.Time) > 30*time.Second {
		return true, false
	}
	return true, observation.Healthy
}

// ApplyNodeServices projects the supplied Nodes' current service health onto cluster
// and returns the corresponding access condition status and reason.
func ApplyNodeServices(cluster *v1alpha1.Cluster, nodes []v1alpha1.Node, leases []coordinationv1.Lease, now time.Time) (metav1.ConditionStatus, string) {
	byName := make(map[string]*coordinationv1.Lease, len(leases))
	for i := range leases {
		byName[leases[i].Name] = &leases[i]
	}
	cluster.Status.TotalNodes = int32(len(nodes))
	cluster.Status.ConnectedNodes, cluster.Status.HealthyServiceNodes = 0, 0
	cluster.Status.UnschedulableNodes = 0
	for i := range nodes {
		node := &nodes[i]
		connected, healthy := NodeServiceHealth(cluster, node, byName["node-heartbeat-"+node.Name], now)
		if connected {
			cluster.Status.ConnectedNodes++
		}
		if healthy {
			cluster.Status.HealthyServiceNodes++
		}
		if node.Spec.Unschedulable {
			cluster.Status.UnschedulableNodes++
		}
	}
	cluster.Status.ReadyNodes, cluster.Status.OnlineNodes = 0, 0
	cluster.Status.DisconnectedNodes = cluster.Status.TotalNodes - cluster.Status.ConnectedNodes
	cluster.Status.DegradedNodes = cluster.Status.ConnectedNodes - cluster.Status.HealthyServiceNodes
	access, reason := metav1.ConditionFalse, "NoNodesRegistered"
	cluster.Status.Phase = v1alpha1.ClusterOffline
	if cluster.Status.TotalNodes > 0 {
		reason = "NodeServicesUnavailable"
		if cluster.Status.HealthyServiceNodes == cluster.Status.TotalNodes {
			access, reason = metav1.ConditionTrue, "NodeServicesHealthy"
			cluster.Status.Phase = v1alpha1.ClusterOnline
		} else if cluster.Status.HealthyServiceNodes > 0 {
			reason = "NodeServicesDegraded"
			cluster.Status.Phase = v1alpha1.ClusterDowngraded
		}
	}
	cluster.Status.DominantFailureReason = ""
	if access != metav1.ConditionTrue {
		cluster.Status.DominantFailureReason = reason
	}
	if cluster.Spec.Cordoned {
		cluster.Status.Phase = v1alpha1.ClusterCordoned
	}
	return access, reason
}
