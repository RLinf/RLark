package node

import (
	"context"
	"errors"
	"strings"
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestDesiredNodeAnnotationsOwnershipAndRecovery(t *testing.T) {
	local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", Labels: map[string]string{"keep": "label"}, Annotations: map[string]string{"foreign": "keep", nodeLabelsOwnerAnnotation: "independent"}}}
	node := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "scope", UID: "management"}, Spec: v1alpha1.NodeSpec{NodeAnnotations: map[string]string{"note": "structured\ntext"}}}
	before := local.DeepCopy()
	owned, err := desiredNodeAnnotations(local, node)
	require.NoError(t, err)
	require.Equal(t, before, local)
	require.Equal(t, local.Labels, owned.Labels)
	require.Equal(t, "independent", owned.Annotations[nodeLabelsOwnerAnnotation])
	repeated, err := desiredNodeAnnotations(owned, node)
	require.NoError(t, err)
	require.Equal(t, owned, repeated)
	delete(owned.Annotations, "note")
	restored, err := desiredNodeAnnotations(owned, node)
	require.NoError(t, err)
	require.Equal(t, "structured\ntext", restored.Annotations["note"])
	node.Spec.NodeAnnotations["note"] = "updated"
	updated, err := desiredNodeAnnotations(restored, node)
	require.NoError(t, err)
	require.Equal(t, "updated", updated.Annotations["note"])
	node.Spec.NodeAnnotations = nil
	cleaned, err := desiredNodeAnnotations(updated, node)
	require.NoError(t, err)
	require.Equal(t, local.Annotations, cleaned.Annotations)
}

func TestNodeAnnotationsFeedbackDistinguishesInvalidIntentFromOwnership(t *testing.T) {
	for _, tc := range []struct {
		name      string
		intent    map[string]string
		ownership string
		foreign   bool
		reason    string
	}{
		{name: "invalid key", intent: map[string]string{"bad key": "private-value"}, reason: "InvalidNodeAnnotations"},
		{name: "reserved key", intent: map[string]string{"rlark.io/city": "private-value"}, reason: "InvalidNodeAnnotations"},
		{name: "budget", intent: map[string]string{"note": strings.Repeat("x", v1alpha1.NodeAnnotationsBudget)}, reason: "InvalidNodeAnnotations"},
		{name: "foreign key", intent: map[string]string{"note": "text"}, foreign: true, reason: "AnnotationOwnershipConflict"},
		{name: "corrupt record", intent: map[string]string{"note": "text"}, ownership: "broken", reason: "AnnotationOwnershipConflict"},
		{name: "invalid persisted values", intent: map[string]string{"note": "text"}, ownership: `{"version":1,"namespace":"scope","nodeUID":"management","backendUID":"backend","annotations":{"rlark.io/city":"private-value"}}`, reason: "AnnotationOwnershipConflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, v1alpha1.AddToScheme(scheme))
			local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", Annotations: map[string]string{"foreign": "keep"}}}
			if tc.foreign {
				local.Annotations["note"] = "text"
			}
			if tc.ownership != "" {
				local.Annotations[nodeAnnotationsOwnerAnnotation] = tc.ownership
			}
			node := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "management", Generation: 2}, Spec: v1alpha1.NodeSpec{NodeAnnotations: tc.intent}}
			_, err := desiredNodeAnnotations(local, node)
			require.Error(t, err)
			var invalid *nodeAnnotationIntentError
			require.Equal(t, tc.reason == "InvalidNodeAnnotations", errors.As(err, &invalid))
			if invalid != nil {
				require.ErrorIs(t, err, invalid.Unwrap(), "preserve validation cause")
			}
			management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(node).WithObjects(node).Build()
			backend := fake.NewClientBuilder().WithScheme(scheme).WithObjects(local).Build()
			r := &pullNodeReconciler{c: NewNodeController(base.Controller{ManagementClient: management, LocalKubeClient: backend})}
			read := func() {
				require.NoError(t, management.Get(ctx, types.NamespacedName{Name: node.Name, Namespace: node.Namespace}, node))
			}
			read()
			require.NoError(t, r.reconcileNodeAnnotations(ctx, local, node))
			read()
			status := node.Status.NodeAnnotationsStatus
			require.Equal(t, v1alpha1.NodeAnnotationsConflict, status.State)
			require.Equal(t, tc.reason, status.Reason)
			require.Equal(t, node.Generation, status.ObservedGeneration)
			require.Equal(t, v1alpha1.NodeAnnotationsRevision(tc.intent), status.DesiredRevision)
			require.NotContains(t, status.Message, "private-value")
			observed := &corev1.Node{}
			require.NoError(t, backend.Get(ctx, types.NamespacedName{Name: local.Name}, observed))
			require.Equal(t, local.Annotations, observed.Annotations, "rejected intent cannot change backend metadata")
			rv := node.ResourceVersion
			require.NoError(t, r.reconcileNodeAnnotations(ctx, local, node))
			read()
			require.Equal(t, rv, node.ResourceVersion, "unchanged classification does not churn status")
			// Correct the input/ownership, then confirm current-generation recovery.
			delete(observed.Annotations, nodeAnnotationsOwnerAnnotation)
			delete(observed.Annotations, "note")
			require.NoError(t, backend.Update(ctx, observed))
			node.Spec.NodeAnnotations = map[string]string{"note": "repaired"}
			node.Generation++
			require.NoError(t, management.Update(ctx, node))
			read()
			require.NoError(t, r.reconcileNodeAnnotations(ctx, observed, node))
			read()
			require.Equal(t, v1alpha1.NodeAnnotationsApplied, node.Status.NodeAnnotationsStatus.State)
			require.Equal(t, "AnnotationsApplied", node.Status.NodeAnnotationsStatus.Reason)
			require.Equal(t, node.Generation, node.Status.NodeAnnotationsStatus.ObservedGeneration)
		})
	}
}

func TestNodeAnnotationsRejectsForeignInvalidAndChangedInstances(t *testing.T) {
	local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", Annotations: map[string]string{"note": "same"}}}
	node := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "scope", UID: "management"}, Spec: v1alpha1.NodeSpec{NodeAnnotations: map[string]string{"note": "same"}}}
	_, err := desiredNodeAnnotations(local, node)
	require.Error(t, err, "same-value foreign annotations cannot be adopted")
	delete(local.Annotations, "note")
	owned, err := desiredNodeAnnotations(local, node)
	require.NoError(t, err)
	for _, mutate := range []func(*corev1.Node){
		func(n *corev1.Node) { n.UID = "replacement" },
		func(n *corev1.Node) { n.Annotations["note"] = "external" },
		func(n *corev1.Node) { n.Annotations[nodeAnnotationsOwnerAnnotation] = "broken" },
		func(n *corev1.Node) {
			n.Annotations[nodeAnnotationsOwnerAnnotation] = `{"version":1,"annotations":{"note":"same"}}`
		},
	} {
		changed := owned.DeepCopy()
		mutate(changed)
		node.Spec.NodeAnnotations = nil
		_, err := desiredNodeAnnotations(changed, node)
		require.Error(t, err)
	}
	for _, intent := range []map[string]string{{"bad key": "text"}, {"rlark.io/city": "text"}, {"kubernetes.io/note": "text"}} {
		node.Spec.NodeAnnotations = intent
		before := local.DeepCopy()
		_, err := desiredNodeAnnotations(local, node)
		require.Error(t, err)
		require.Equal(t, before, local)
	}
}

func TestNodeAnnotationsBackendFailureRestartAndStaleSpec(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", ResourceVersion: "1", Annotations: map[string]string{"foreign": "keep"}}}
	node := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "management", Generation: 1}, Spec: v1alpha1.NodeSpec{NodeAnnotations: map[string]string{"note": "a"}}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(node).WithObjects(node).Build()
	backend := &labelFaultClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(local).Build(), failPatch: true}
	r := &pullNodeReconciler{c: NewNodeController(base.Controller{ManagementClient: management, LocalKubeClient: backend})}
	key := types.NamespacedName{Name: "node", Namespace: "scope"}
	read := func() {
		require.NoError(t, management.Get(ctx, key, node))
		require.NoError(t, backend.Get(ctx, types.NamespacedName{Name: "node"}, local))
	}
	read()
	require.Error(t, r.reconcileNodeAnnotations(ctx, local, node))
	read()
	require.Equal(t, v1alpha1.NodeAnnotationsFailed, node.Status.NodeAnnotationsStatus.State)
	require.Equal(t, "BackendWriteFailed", node.Status.NodeAnnotationsStatus.Reason)
	require.Error(t, r.reconcileNodeAnnotations(ctx, local, node), "unchanged failure must retry")
	backend.failPatch = false
	backend.afterPatch = func() {
		current := &v1alpha1.Node{}
		require.NoError(t, management.Get(ctx, key, current))
		current.Spec.NodeAnnotations["note"] = "b"
		current.Generation = 2
		require.NoError(t, management.Update(ctx, current))
	}
	read()
	require.Error(t, r.reconcileNodeAnnotations(ctx, local, node), "stale Spec cannot publish Applied")
	backend.afterPatch = nil
	r = &pullNodeReconciler{c: NewNodeController(base.Controller{ManagementClient: management, LocalKubeClient: backend})}
	read()
	require.NoError(t, r.reconcileNodeAnnotations(ctx, local, node))
	read()
	require.Equal(t, "b", local.Annotations["note"])
	require.Equal(t, "keep", local.Annotations["foreign"])
	require.Equal(t, int64(2), node.Status.NodeAnnotationsStatus.ObservedGeneration)
	require.Equal(t, v1alpha1.NodeAnnotationsApplied, node.Status.NodeAnnotationsStatus.State)
	rv := node.ResourceVersion
	require.NoError(t, r.reconcileNodeAnnotations(ctx, local, node))
	read()
	require.Equal(t, rv, node.ResourceVersion)
	node.Spec.NodeAnnotations = nil
	require.NoError(t, management.Update(ctx, node))
	read()
	require.NoError(t, r.reconcileNodeAnnotations(ctx, local, node))
	read()
	require.Equal(t, map[string]string{"foreign": "keep"}, local.Annotations)
}
