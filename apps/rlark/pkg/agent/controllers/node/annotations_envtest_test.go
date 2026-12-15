package node

import (
	"context"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	rlarkenvtest "github.com/rlinf/rlark/apps/rlark/pkg/testutil/envtest"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestNodeAnnotationsAgainstAPIServer(t *testing.T) {
	cfg := rlarkenvtest.Start(t)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	api, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	require.NoError(t, api.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "scope"}}))
	require.NoError(t, api.Create(ctx, &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "scope"}}))
	local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Labels: map[string]string{nodeEnabledLabel: "true"}, Annotations: map[string]string{"foreign": strings.Repeat("x", 220<<10), "rlark.io/city": "native-city"}}}
	require.NoError(t, api.Create(ctx, local))
	management := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", Annotations: map[string]string{"rlark.io/city": "management-city", "rlark.io/created-by": "administrator", "example.com/note": "management-only"}}, Spec: v1alpha1.NodeSpec{NodeAnnotations: map[string]string{"example.com/note": strings.Repeat("x", 24<<10)}}}
	require.NoError(t, api.Create(ctx, management))
	management.Spec.Unschedulable = true
	require.NoError(t, api.Update(ctx, management))
	task := &v1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "scope"}}
	require.NoError(t, api.Create(ctx, task))
	task.Spec.DrainRequests = []v1alpha1.TaskDrainRequest{{OperationID: "removed-drain", NodeName: local.Name, NodeUID: string(local.UID)}}
	require.NoError(t, api.Update(ctx, task))
	controller := NewNodeController(base.Controller{ManagementClient: api, LocalKubeClient: api, ManagementNamespace: "scope", AgentType: string(v1alpha1.AgentTypeKubernetes)})
	pull := &pullNodeReconciler{c: controller}
	read := func() {
		require.NoError(t, api.Get(ctx, types.NamespacedName{Name: "node"}, local))
		require.NoError(t, api.Get(ctx, types.NamespacedName{Name: "node", Namespace: "scope"}, management))
	}
	// Native metadata budget includes foreign annotations and the ownership
	// record. API rejection cannot authorize pruning another writer's values.
	read()
	_, err = pull.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(management)})
	require.Error(t, err)
	read()
	require.Equal(t, v1alpha1.NodeAnnotationsFailed, management.Status.NodeAnnotationsStatus.State)
	require.Equal(t, "BackendWriteFailed", management.Status.NodeAnnotationsStatus.Reason,
		"native total-annotation capacity rejection is not invalid desired input")
	require.Len(t, local.Annotations["foreign"], 220<<10)
	require.NotContains(t, local.Annotations, "example.com/note")
	require.Equal(t, "true", local.Labels[nodeUnschedulableLabel], "native annotation-budget rejection must not skip scheduling sync")
	require.NoError(t, api.Get(ctx, client.ObjectKeyFromObject(task), task))
	require.Empty(t, task.Spec.DrainRequests, "annotation-budget rejection must not skip releasing stale drain requests")
	local.Annotations["foreign"] = "keep"
	require.NoError(t, api.Update(ctx, local))
	read()
	require.NoError(t, pull.reconcileNodeAnnotations(ctx, local, management))
	read()
	require.Equal(t, v1alpha1.NodeAnnotationsApplied, management.Status.NodeAnnotationsStatus.State)
	require.Contains(t, local.Annotations, nodeAnnotationsOwnerAnnotation)
	require.Equal(t, "management-only", management.Annotations["example.com/note"])
	push := &pushNodeReconciler{c: controller}
	_, err = push.updateManagementNode(ctx, logr.Discard(), push.buildRLarkNodeFromK8sNode(local, nil), false)
	require.NoError(t, err)
	read()
	require.Equal(t, "native-city", management.Status.ObservedNodeAnnotations["rlark.io/city"])
	require.Equal(t, "management-city", management.Annotations["rlark.io/city"])
	require.Equal(t, "administrator", management.Annotations["rlark.io/created-by"])
	require.NotContains(t, management.Status.ObservedNodeAnnotations, nodeAnnotationsOwnerAnnotation)
	// External drift blocks release until explicit native repair.
	lastOwned := local.Annotations["example.com/note"]
	local.Annotations["example.com/note"] = "external"
	require.NoError(t, api.Update(ctx, local))
	management.Spec.NodeAnnotations = nil
	require.NoError(t, api.Update(ctx, management))
	read()
	require.NoError(t, pull.reconcileNodeAnnotations(ctx, local, management))
	read()
	require.Equal(t, v1alpha1.NodeAnnotationsConflict, management.Status.NodeAnnotationsStatus.State)
	require.Equal(t, "external", local.Annotations["example.com/note"])
	local.Annotations["example.com/note"] = lastOwned
	require.NoError(t, api.Update(ctx, local))
	read()
	require.NoError(t, pull.reconcileNodeAnnotations(ctx, local, management))
	read()
	require.NotContains(t, local.Annotations, "example.com/note")
	require.Equal(t, "keep", local.Annotations["foreign"])
	// A genuinely empty backend observation removes old keys but remains {},
	// not unknown. Control-plane metadata and label state remain independent.
	local.Annotations = nil
	require.NoError(t, api.Update(ctx, local))
	read()
	_, err = push.updateManagementNode(ctx, logr.Discard(), push.buildRLarkNodeFromK8sNode(local, nil), false)
	require.NoError(t, err)
	observed := &unstructured.Unstructured{}
	observed.SetGroupVersionKind(v1alpha1.GroupVersion.WithKind("Node"))
	require.NoError(t, api.Get(ctx, types.NamespacedName{Name: "node", Namespace: "scope"}, observed))
	annotations, found, err := unstructured.NestedStringMap(observed.Object, "status", "observedNodeAnnotations")
	require.NoError(t, err)
	require.True(t, found)
	require.Empty(t, annotations)
	read()
	require.Equal(t, "management-city", management.Annotations["rlark.io/city"])
}
