package httpapi

import (
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodeplacement"
	"github.com/stretchr/testify/require"
)

func TestClusterServiceSummarySeparatesNodeConnectionFromRole(t *testing.T) {
	cluster := v1alpha1.Cluster{Spec: v1alpha1.ClusterSpec{ManagementMode: v1alpha1.ClusterManagementModeNodeOnly}, Status: v1alpha1.ClusterStatus{Phase: v1alpha1.ClusterOnline, ConnectedNodes: 2, ReadyNodes: 0}}
	nodes := []v1alpha1.Node{{Spec: v1alpha1.NodeSpec{Runtime: v1alpha1.NodeRuntimeReference{Type: v1alpha1.AgentTypeRaw}}}, {Spec: v1alpha1.NodeSpec{Runtime: v1alpha1.NodeRuntimeReference{Type: v1alpha1.AgentTypeDocker}}}}
	info := buildClusterInfo(cluster, nodes, 0)
	require.True(t, info.NodeServiceOnly)
	require.Equal(t, 2, info.ConnectedNodes)
	require.Zero(t, info.ReadyNodes)
	require.Equal(t, v1alpha1.ClusterOnline, info.Phase)
	nodes[1].Spec.Runtime.Type = v1alpha1.AgentTypeKubernetes
	require.True(t, buildClusterInfo(cluster, nodes, 0).NodeServiceOnly, "runtime does not determine management mode")
	require.True(t, buildClusterInfo(cluster, nil, 0).NodeServiceOnly, "empty node-only clusters retain their mode")
	require.False(t, nodeplacement.ClusterAcceptsWorkloads(&cluster))
	require.Error(t, drainClusterSpec(&cluster))
	require.Error(t, undrainClusterSpec(&cluster))
	cluster.Spec.ManagementMode = ""
	require.False(t, buildClusterInfo(cluster, nodes, 0).NodeServiceOnly)
	require.Equal(t, v1alpha1.ClusterManagementModeClusterAgent, buildClusterInfo(cluster, nodes, 0).ManagementMode)
}
