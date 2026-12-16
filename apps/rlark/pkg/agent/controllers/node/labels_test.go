package node

import (
	"context"
	"errors"
	"testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestDesiredNodeLabelsOwnershipAndRecovery(t *testing.T) {
	local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", Labels: map[string]string{"foreign": "keep"}}}
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "scope", UID: "management"}, Spec: rlarkv1alpha1.NodeSpec{NodeLabels: map[string]string{"group": "a"}}}
	first, err := desiredNodeLabels(local, node)
	require.NoError(t, err)
	require.Equal(t, "keep", first.Labels["foreign"])
	require.NotContains(t, local.Labels, "group", "mutated cached object")
	repeated, err := desiredNodeLabels(first, node)
	require.NoError(t, err)
	require.Equal(t, first, repeated)
	node.Spec.NodeLabels = map[string]string{"group": "b"}
	next, err := desiredNodeLabels(first, node)
	require.NoError(t, err)
	require.Equal(t, "b", next.Labels["group"])
	node.Spec.NodeLabels = nil
	cleaned, err := desiredNodeLabels(next, node)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"foreign": "keep"}, cleaned.Labels)
	require.NotContains(t, cleaned.Annotations, nodeLabelsOwnerAnnotation)
}

func TestDirectAPIInvalidNodeLabelIntentHasNoBackendEffects(t *testing.T) {
	for _, labels := range []map[string]string{
		{"bad key": "value"}, {"team": "bad value"}, {"rlark.io/enabled": "true"}, {"node.kubernetes.io/role": "worker"},
	} {
		local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", Labels: map[string]string{"foreign": "keep"}}}
		node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "scope", UID: "management"}, Spec: rlarkv1alpha1.NodeSpec{NodeLabels: labels}}
		before := local.DeepCopy()
		next, err := desiredNodeLabels(local, node)
		require.Error(t, err)
		require.Nil(t, next)
		require.Equal(t, before, local)
	}
}

func TestDesiredNodeLabelsRejectsForeignAndChangedInstances(t *testing.T) {
	local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", Labels: map[string]string{"group": "a"}}}
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "scope", UID: "management"}, Spec: rlarkv1alpha1.NodeSpec{NodeLabels: map[string]string{"group": "a"}}}
	_, err := desiredNodeLabels(local, node)
	require.Error(t, err, "even same-value foreign label must not be adopted")
	delete(local.Labels, "group")
	owned, err := desiredNodeLabels(local, node)
	require.NoError(t, err)
	for _, mutation := range []func(*corev1.Node){
		func(n *corev1.Node) { n.UID = "replacement" },
		func(n *corev1.Node) { n.Labels["group"] = "foreign" },
		func(n *corev1.Node) { n.Annotations[nodeLabelsOwnerAnnotation] = "broken" },
		func(n *corev1.Node) {
			n.Annotations[nodeLabelsOwnerAnnotation] = `{"version":1,"labels":{"group":"a"}}`
		},
	} {
		changed := owned.DeepCopy()
		mutation(changed)
		node.Spec.NodeLabels = nil
		_, err := desiredNodeLabels(changed, node)
		require.Error(t, err)
	}
}

type labelFaultClient struct {
	client.Client
	failPatch  bool
	afterPatch func()
}

func (c *labelFaultClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if c.failPatch {
		return errors.New("backend unavailable")
	}
	err := c.Client.Patch(ctx, obj, patch, opts...)
	if err == nil && c.afterPatch != nil {
		c.afterPatch()
	}
	return err
}

func TestNodeLabelsStaleSpecCannotPublishApplied(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, rlarkv1alpha1.AddToScheme(scheme))
	local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", ResourceVersion: "1"}}
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "management", Generation: 1}, Spec: rlarkv1alpha1.NodeSpec{NodeLabels: map[string]string{"group": "a"}}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(node).WithObjects(node).Build()
	backend := &labelFaultClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(local).Build()}
	key := types.NamespacedName{Name: "node", Namespace: "scope"}
	backend.afterPatch = func() {
		current := &rlarkv1alpha1.Node{}
		require.NoError(t, management.Get(ctx, key, current))
		current.Spec.NodeLabels["group"] = "b"
		current.Generation = 2
		require.NoError(t, management.Update(ctx, current))
	}
	r := &pullNodeReconciler{c: NewNodeController(base.Controller{ManagementClient: management, LocalKubeClient: backend})}
	require.NoError(t, management.Get(ctx, key, node))
	require.NoError(t, backend.Get(ctx, types.NamespacedName{Name: "node"}, local))
	require.Error(t, r.reconcileNodeLabels(ctx, local, node), "stale observation must lose the status CAS")
	require.NoError(t, management.Get(ctx, key, node))
	require.Nil(t, node.Status.NodeLabelsStatus)
	backend.afterPatch = nil
	require.NoError(t, backend.Get(ctx, types.NamespacedName{Name: "node"}, local))
	require.NoError(t, r.reconcileNodeLabels(ctx, local, node))
	require.NoError(t, management.Get(ctx, key, node))
	require.Equal(t, int64(2), node.Status.NodeLabelsStatus.ObservedGeneration)
	require.Equal(t, rlarkv1alpha1.NodeLabelsApplied, node.Status.NodeLabelsStatus.State)
}

func TestNodeLabelsExternalDriftBlocksDeletionUntilRepair(t *testing.T) {
	local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend"}}
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "scope", UID: "management"}, Spec: rlarkv1alpha1.NodeSpec{NodeLabels: map[string]string{"group": "a"}}}
	owned, err := desiredNodeLabels(local, node)
	require.NoError(t, err)
	owned.Labels["group"] = "external"
	node.Spec.NodeLabels = nil
	_, err = desiredNodeLabels(owned, node)
	require.Error(t, err)
	require.Equal(t, "external", owned.Labels["group"])
	require.Contains(t, owned.Annotations, nodeLabelsOwnerAnnotation)
	// Explicit native repair restores the last owned value; the next pass can
	// safely finish deletion using the persisted marker.
	owned.Labels["group"] = "a"
	cleaned, err := desiredNodeLabels(owned, node)
	require.NoError(t, err)
	require.NotContains(t, cleaned.Labels, "group")
}

func TestNodeLabelsBackendFailureAndRestartRecovery(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, rlarkv1alpha1.AddToScheme(scheme))
	local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", ResourceVersion: "1", Labels: map[string]string{"foreign": "keep"}}}
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "management", Generation: 1}, Spec: rlarkv1alpha1.NodeSpec{NodeLabels: map[string]string{"group": "a"}}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(node).WithObjects(node).Build()
	backend := &labelFaultClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(local).Build(), failPatch: true}
	r := &pullNodeReconciler{c: NewNodeController(base.Controller{ManagementClient: management, LocalKubeClient: backend})}
	read := func() {
		require.NoError(t, backend.Get(ctx, types.NamespacedName{Name: "node"}, local))
		require.NoError(t, management.Get(ctx, types.NamespacedName{Name: "node", Namespace: "scope"}, node))
	}
	read()
	require.Error(t, r.reconcileNodeLabels(ctx, local, node))
	read()
	require.Equal(t, rlarkv1alpha1.NodeLabelsFailed, node.Status.NodeLabelsStatus.State)
	require.Empty(t, node.Status.NodeLabelsStatus.AppliedRevision)
	// An unchanged failure still requests retry even when status publication is throttled.
	require.Error(t, r.reconcileNodeLabels(ctx, local, node))
	backend.failPatch = false
	r = &pullNodeReconciler{c: NewNodeController(base.Controller{ManagementClient: management, LocalKubeClient: backend})}
	read()
	require.NoError(t, r.reconcileNodeLabels(ctx, local, node))
	read()
	require.Equal(t, "a", local.Labels["group"])
	require.Equal(t, "keep", local.Labels["foreign"])
	require.Equal(t, rlarkv1alpha1.NodeLabelsApplied, node.Status.NodeLabelsStatus.State)
	require.Equal(t, int64(1), node.Status.NodeLabelsStatus.ObservedGeneration)
	version := node.ResourceVersion
	require.NoError(t, r.reconcileNodeLabels(ctx, local, node))
	read()
	require.Equal(t, version, node.ResourceVersion, "self-triggered watch must not write status repeatedly")
	node.Spec.NodeLabels = nil
	require.NoError(t, management.Update(ctx, node))
	read()
	require.NoError(t, r.reconcileNodeLabels(ctx, local, node))
	read()
	require.NotContains(t, local.Labels, "group")
	require.NotContains(t, local.Annotations, nodeLabelsOwnerAnnotation)
	require.Equal(t, "keep", local.Labels["foreign"])
}
