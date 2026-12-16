package server

import (
	"context"
	"testing"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestKubernetesAgentRejectsNodeOnlyBeforeSideEffects(t *testing.T) {
	for _, mode := range []v1alpha1.ClusterManagementMode{"", v1alpha1.ClusterManagementModeClusterAgent, v1alpha1.ClusterManagementModeNodeOnly} {
		t.Run(string(mode), func(t *testing.T) {
			cluster := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "rlark-lab"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "rlark-lab", ManagementMode: mode}}
			management, kube := clientset.NewSimpleClientset(cluster), fake.NewSimpleClientset()
			s := &Server{rlarkClient: management, kubeClient: kube}
			if mode == v1alpha1.ClusterManagementModeNodeOnly {
				require.ErrorIs(t, s.checkClusterAgentMode(context.Background(), "lab"), errClusterManagementModeMismatch)
				require.ErrorIs(t, s.registerAgent(context.Background(), "lab"), errClusterManagementModeMismatch)
				require.Empty(t, kube.Actions(), "rejection must precede namespace/RBAC creation")
				for _, action := range management.Actions() {
					require.NotEqual(t, "update", action.GetVerb())
				}
				cluster.Spec.ManagementMode = v1alpha1.ClusterManagementModeClusterAgent
				_, err := management.RlinfV1alpha1().Clusters().Update(context.Background(), cluster, metav1.UpdateOptions{})
				require.NoError(t, err)
			}
			require.NoError(t, s.checkClusterAgentMode(context.Background(), "lab"))
			require.NoError(t, s.registerAgent(context.Background(), "lab"))
		})
	}
}
