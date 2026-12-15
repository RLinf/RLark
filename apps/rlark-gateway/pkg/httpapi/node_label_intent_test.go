package httpapi

import (
	"context"
	"testing"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNodeLabelIntentWriteValidation(t *testing.T) {
	ctx := context.Background()
	client := clientset.NewSimpleClientset(&v1alpha1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope"},
		Spec:       v1alpha1.NodeSpec{NodeLabels: map[string]string{"team": "a"}},
	})
	accessor := registerAccessors(client)["nodes"]
	_, err := accessor.patch(ctx, "scope", "node", []byte(`{"spec":{"nodeLabels":{"rlark.io/enabled":"true"}}}`))
	require.True(t, apierrors.IsInvalid(err), "%v", err)
	_, err = accessor.patch(ctx, "scope", "node", []byte(`{"spec":{"nodeLabels":{"team":null,"zone":"b"}}}`))
	require.NoError(t, err)
	updated, err := client.RlinfV1alpha1().Nodes("scope").Get(ctx, "node", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"zone": "b"}, updated.Spec.NodeLabels)
	_, err = accessor.create(ctx, "scope", []byte(`{"metadata":{"name":"bad"},"spec":{"nodeLabels":{"bad key":"a"}}}`))
	require.True(t, apierrors.IsInvalid(err), "%v", err)
}

func TestNodeAnnotationIntentWriteValidation(t *testing.T) {
	ctx := context.Background()
	client := clientset.NewSimpleClientset(&v1alpha1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", Annotations: map[string]string{"rlark.io/city": "management"}},
		Spec:       v1alpha1.NodeSpec{NodeAnnotations: map[string]string{"note": "old"}},
	})
	accessor := registerAccessors(client)["nodes"]
	_, err := accessor.patch(ctx, "scope", "node", []byte(`{"spec":{"nodeAnnotations":{"rlark.io/city":"backend"}}}`))
	require.True(t, apierrors.IsInvalid(err), "%v", err)
	_, err = accessor.patch(ctx, "scope", "node", []byte(`{"spec":{"nodeAnnotations":{"note":null,"example.com/note":"structured\ntext"}}}`))
	require.NoError(t, err)
	updated, err := client.RlinfV1alpha1().Nodes("scope").Get(ctx, "node", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"example.com/note": "structured\ntext"}, updated.Spec.NodeAnnotations)
	require.Equal(t, "management", updated.Annotations["rlark.io/city"])
	_, err = accessor.create(ctx, "scope", []byte(`{"metadata":{"name":"bad"},"spec":{"nodeAnnotations":{"bad key":"text"}}}`))
	require.True(t, apierrors.IsInvalid(err), "%v", err)
}
