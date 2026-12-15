package server

import (
	"context"
	"fmt"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// checkClusterAgentMode gates Kubernetes Agent HTTP requests without creating
// resources. A missing scope permits first registration; ensureCluster validates
// again before any migration, namespace or RBAC effects.
func (s *Server) checkClusterAgentMode(ctx context.Context, agentID string) error {
	clusters, err := s.rlarkClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("read Cluster management mode: %w", err)
	}
	namespace := apis.RLarkAgentNamespacePrefix + agentID
	matches := 0
	for _, cluster := range clusters.Items {
		if cluster.Spec.AgentNamespace != namespace {
			continue
		}
		matches++
		if cluster.Spec.EffectiveManagementMode() != v1alpha1.ClusterManagementModeClusterAgent {
			return fmt.Errorf("%w: Kubernetes Agents require ClusterAgent", errClusterManagementModeMismatch)
		}
	}
	if matches > 1 {
		return fmt.Errorf("ambiguous Cluster scope")
	}
	return nil
}
