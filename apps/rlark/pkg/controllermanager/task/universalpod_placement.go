package task

import (
	"context"
	"fmt"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	definition "github.com/rlinf/rlark/apps/rlark/pkg/execution/workload/universalpod"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodeplacement"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// UniversalPodPlacement resolves an explicit node, not a best-effort scheduler.
// Connection health is not execution authority: binding requires management-owned
// Node identity, matching tenant and an unambiguous NodeOnly Cluster owner.
type UniversalPodPlacement struct{ Client client.Client }

func (p UniversalPodPlacement) Node(ctx context.Context, req runtime.ApplyRequest) (api.UniversalPodNodeReference, error) {
	if p.Client == nil {
		return api.UniversalPodNodeReference{}, fmt.Errorf("placement requires management client")
	}
	ns, _, def, err := definition.ParseDefinition(req.Desired.Manifest)
	if err != nil {
		return api.UniversalPodNodeReference{}, err
	}
	spec := def.Template.Spec
	name := spec.NodeName
	if name == "" && spec.Affinity != nil && spec.Affinity.NodeAffinity != nil {
		required := spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
		if required != nil && len(required.NodeSelectorTerms) == 1 {
			for _, field := range required.NodeSelectorTerms[0].MatchFields {
				if field.Key == "metadata.name" && field.Operator == corev1.NodeSelectorOpIn && len(field.Values) == 1 {
					name = field.Values[0]
				}
			}
		}
	}
	if name == "" {
		return api.UniversalPodNodeReference{}, fmt.Errorf("UniversalPod requires one explicit nodeName or single-node metadata.name affinity")
	}
	var task api.Task
	if err := p.Client.Get(ctx, types.NamespacedName{Namespace: req.Task.Logical.Namespace, Name: req.Task.Logical.Name}, &task); err != nil {
		return api.UniversalPodNodeReference{}, err
	}
	if string(task.UID) != req.Task.ObjectUID || task.Generation != req.Task.Generation {
		return api.UniversalPodNodeReference{}, fmt.Errorf("task changed during placement")
	}
	var node api.Node
	if err := p.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &node); err != nil {
		return api.UniversalPodNodeReference{}, err
	}
	if node.UID == "" || node.Spec.Identity.ID == "" || node.Spec.Identity.Tenant == "" || node.Spec.Identity.Tenant != tenant.IDOf(&task) || tenant.IDOf(&node) != node.Spec.Identity.Tenant || node.Spec.Runtime.Type != api.AgentTypeDocker || !node.DeletionTimestamp.IsZero() {
		return api.UniversalPodNodeReference{}, fmt.Errorf("node identity, tenant or runtime does not authorize this binding")
	}
	if node.Spec.Runtime.Name != "" && node.Spec.Runtime.Name != string(req.Revision.RuntimeID) {
		return api.UniversalPodNodeReference{}, fmt.Errorf("node runtime instance mismatch")
	}
	matched, err := nodeplacement.MatchesPod(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: node.Name, Labels: node.Spec.NodeLabels}}, &spec)
	if err != nil {
		return api.UniversalPodNodeReference{}, err
	}
	if !matched {
		return api.UniversalPodNodeReference{}, fmt.Errorf("explicit node does not satisfy placement constraints")
	}
	var clusters api.ClusterList
	if err := p.Client.List(ctx, &clusters); err != nil {
		return api.UniversalPodNodeReference{}, err
	}
	var cluster *api.Cluster
	for i := range clusters.Items {
		c := &clusters.Items[i]
		if c.Spec.AgentNamespace == ns {
			if cluster != nil {
				return api.UniversalPodNodeReference{}, fmt.Errorf("ambiguous Cluster namespace ownership")
			}
			cluster = c
		}
	}
	if cluster == nil || cluster.UID == "" || cluster.Spec.EffectiveManagementMode() != api.ClusterManagementModeNodeOnly || tenant.IDOf(cluster) != node.Spec.Identity.Tenant || !cluster.DeletionTimestamp.IsZero() || cluster.Spec.Delisted {
		return api.UniversalPodNodeReference{}, fmt.Errorf("node has no authorized NodeOnly Cluster scope")
	}
	owned := false
	for _, owner := range node.OwnerReferences {
		if owner.APIVersion == api.GroupVersion.String() && owner.Kind == "Cluster" && owner.Name == cluster.Name && owner.UID == cluster.UID {
			owned = true
		}
	}
	if !owned {
		return api.UniversalPodNodeReference{}, fmt.Errorf("node Cluster ownership is not proven")
	}
	if req.Current == nil && (node.Spec.Unschedulable || len(node.Spec.Operations) != 0 || cluster.Spec.Cordoned || cluster.Spec.Draining) {
		return api.UniversalPodNodeReference{}, fmt.Errorf("node or Cluster rejects new placement")
	}
	const prefix = apis.RLarkAgentNamespacePrefix
	if len(ns) <= len(prefix) || ns[:len(prefix)] != prefix {
		return api.UniversalPodNodeReference{}, fmt.Errorf("unsupported Cluster agent namespace")
	}
	return api.UniversalPodNodeReference{TenantID: node.Spec.Identity.Tenant, ClusterID: ns[len(prefix):], ClusterUID: string(cluster.UID), NodeID: node.Spec.Identity.ID, NodeUID: string(node.UID)}, nil
}
