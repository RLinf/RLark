package resources

import (
	"context"
	"errors"
	"testing"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestNodeAccessorValidationAndReadRecovery(t *testing.T) {
	ctx := context.Background()
	kube := clientset.NewSimpleClientset(&v1alpha1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope"},
		Spec: v1alpha1.NodeSpec{
			Identity:        v1alpha1.NodeIdentity{ID: "machine"},
			Runtime:         v1alpha1.NodeRuntimeReference{Type: v1alpha1.AgentTypeRaw},
			NodeAnnotations: map[string]string{"note": "old"},
		},
	})
	nodes := kube.RlinfV1alpha1().Nodes("scope")
	readFailure := errors.New("read unavailable")
	readErr := readFailure
	accessor := (Client[v1alpha1.Node]{
		Get: func(ctx context.Context, _, name string, opts metav1.GetOptions) (*v1alpha1.Node, error) {
			if readErr != nil {
				return nil, readErr
			}
			return nodes.Get(ctx, name, opts)
		},
		Create: func(ctx context.Context, _ string, node *v1alpha1.Node, opts metav1.CreateOptions) (*v1alpha1.Node, error) {
			return nodes.Create(ctx, node, opts)
		},
		Update: func(ctx context.Context, _ string, node *v1alpha1.Node, opts metav1.UpdateOptions) (*v1alpha1.Node, error) {
			return nodes.Update(ctx, node, opts)
		},
		Patch: func(ctx context.Context, _, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*v1alpha1.Node, error) {
			return nodes.Patch(ctx, name, pt, data, opts, subresources...)
		},
	}).Accessor()
	patch := []byte(`{"spec":{"nodeAnnotations":{"note":null,"example.com/note":"new"}}}`)
	_, err := accessor.Patch(ctx, "scope", "node", patch)
	require.ErrorIs(t, err, readFailure)
	require.Empty(t, kube.Actions())
	readErr = nil
	for _, body := range []string{
		`{"spec":{"identity":{"id":"other"}}}`,
		`{"spec":{"nodeLabels":{"rlark.io/enabled":"true"}}}`,
		`{"spec":{"nodeAnnotations":{"rlark.io/city":"backend"}}}`,
	} {
		_, err = accessor.Patch(ctx, "scope", "node", []byte(body))
		require.True(t, apierrors.IsInvalid(err), "%v", err)
	}
	for _, action := range kube.Actions() {
		require.Equal(t, "get", action.GetVerb())
	}
	_, err = accessor.Create(ctx, "scope", []byte(`{"metadata":{"name":"bad"},"spec":{"nodeAnnotations":{"bad key":"text"}}}`))
	require.True(t, apierrors.IsInvalid(err), "%v", err)
	_, err = accessor.Update(ctx, "scope", "node", []byte(`{"metadata":{"name":"node"},"spec":{"identity":{"id":"other"},"runtime":{"type":"Raw"}}}`))
	require.True(t, apierrors.IsInvalid(err), "%v", err)
	_, err = accessor.Patch(ctx, "scope", "node", patch)
	require.NoError(t, err)
	current, err := nodes.Get(ctx, "node", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"example.com/note": "new"}, current.Spec.NodeAnnotations)
	require.Equal(t, "machine", current.Spec.Identity.ID)
}
