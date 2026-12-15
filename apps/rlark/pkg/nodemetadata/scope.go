package nodemetadata

import (
	"fmt"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// ClusterForNamespace resolves authoritative scope without trusting lookup
// labels or equating a namespace with the Cluster name. It does not select mode.
func ClusterForNamespace(clusters []v1alpha1.Cluster, namespace string) (*v1alpha1.Cluster, error) {
	if namespace == "" {
		return nil, fmt.Errorf("empty node namespace")
	}
	var found *v1alpha1.Cluster
	for i := range clusters {
		if clusters[i].Spec.AgentNamespace != namespace {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("multiple Clusters claim namespace %q", namespace)
		}
		found = &clusters[i]
	}
	if found == nil {
		return nil, fmt.Errorf("no Cluster owns namespace %q", namespace)
	}
	return found, nil
}

// ValidateKubernetesScope rejects foreign tenants and incompatible lifecycle or
// runtime declarations. Legacy absent runtime/tenant fields retain default reads.
func ValidateKubernetesScope(node *v1alpha1.Node, cluster *v1alpha1.Cluster) error {
	if node.Namespace != cluster.Spec.AgentNamespace || tenant.IDOf(node) != tenant.IDOf(cluster) || !node.DeletionTimestamp.IsZero() || !cluster.DeletionTimestamp.IsZero() || cluster.Spec.Delisted || cluster.Spec.EffectiveManagementMode() != v1alpha1.ClusterManagementModeClusterAgent {
		return fmt.Errorf("node Cluster scope, tenant or lifecycle conflict")
	}
	runtime := node.Spec.Runtime.Type
	if runtime == "" {
		//nolint:staticcheck // Read legacy runtime declarations without adopting them.
		runtime = node.Spec.AgentType
	}
	if node.Spec.Identity.ID != "" || (runtime != "" && runtime != v1alpha1.AgentTypeKubernetes) {
		return fmt.Errorf("node runtime or service identity is not Kubernetes discovery")
	}
	for _, owner := range node.OwnerReferences {
		if owner.Kind == "Cluster" && (owner.APIVersion != v1alpha1.GroupVersion.String() || owner.Name != cluster.Name || owner.UID != cluster.UID) {
			return fmt.Errorf("node belongs to a different Cluster instance")
		}
	}
	return nil
}
