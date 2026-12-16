package server

import (
	"context"
	"fmt"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const clusterAgentNamespaceIndex = "agentNamespace"

func clusterAgentNamespaceKeys(object any) ([]string, error) {
	cluster, ok := object.(*v1alpha1.Cluster)
	if !ok {
		return nil, fmt.Errorf("unexpected Cluster cache object %T", object)
	}
	return []string{cluster.Spec.AgentNamespace}, nil
}

func (s *Server) nodeScopeCandidates(ctx context.Context, namespace string, register bool) ([]v1alpha1.Cluster, error) {
	// Enrollment checks the authoritative complete set, including concurrent
	// creators. Routine requests never fall back to a full API List.
	if register {
		var result []v1alpha1.Cluster
		continuation := ""
		for {
			page, err := s.rlarkClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{Limit: 200, Continue: continuation})
			if err != nil {
				return nil, err
			}
			for _, cluster := range page.Items {
				if cluster.Spec.AgentNamespace == namespace {
					result = append(result, cluster)
				}
			}
			if page.Continue == "" {
				return result, nil
			}
			continuation = page.Continue
		}
	}
	if s.clusterInformer == nil || !s.clusterInformer.HasSynced() {
		return nil, fmt.Errorf("cluster scope cache unavailable")
	}
	objects, err := s.clusterInformer.GetIndexer().ByIndex(clusterAgentNamespaceIndex, namespace)
	if err != nil {
		return nil, err
	}
	if len(objects) == 0 {
		return nil, fmt.Errorf("cluster scope not yet observed")
	}
	if len(objects) != 1 {
		return nil, fmt.Errorf("%w: ambiguous cached Cluster scope", errNodeScopeDenied)
	}
	cached := objects[0].(*v1alpha1.Cluster)
	current, err := s.rlarkClient.RlinfV1alpha1().Clusters().Get(ctx, cached.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if current.UID != cached.UID || current.Spec.AgentNamespace != namespace {
		return nil, fmt.Errorf("%w: Cluster scope instance changed", errNodeScopeDenied)
	}
	return []v1alpha1.Cluster{*current}, nil
}
