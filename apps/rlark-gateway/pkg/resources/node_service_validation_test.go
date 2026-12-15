package resources

import (
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

func TestServiceNodeBusinessValidationWithoutCEL(t *testing.T) {
	for _, runtime := range []v1alpha1.AgentType{v1alpha1.AgentTypeDocker, v1alpha1.AgentTypeRaw} {
		t.Run(string(runtime), func(t *testing.T) {
			current := &v1alpha1.Node{Spec: v1alpha1.NodeSpec{
				Identity: v1alpha1.NodeIdentity{ID: "machine"},
				Runtime:  v1alpha1.NodeRuntimeReference{Type: runtime},
			}}
			next := current.DeepCopy()
			next.Spec.Identity.ID = "other"
			require.True(t, apierrors.IsInvalid(validateNodeIdentityUpdate(current, next)))
			next = current.DeepCopy()
			next.Spec.Runtime.Type = v1alpha1.AgentTypeKubernetes
			require.True(t, apierrors.IsInvalid(validateNodeIdentityUpdate(current, next)))
			next = current.DeepCopy()
			next.Spec.NodeLabels = map[string]string{"team": "a"}
			require.NoError(t, validateNodeIdentityUpdate(current, next))
			require.NoError(t, validateNodeLabelIntent(next))
			next.Spec.Operations = []v1alpha1.NodeOperationRequest{{ID: "drain", Type: v1alpha1.NodeOperationDrain}}
			require.True(t, apierrors.IsInvalid(validateNodeLabelIntent(next)))
			// Unregistered legacy intent can still acquire an identity.
			current.Spec.Identity.ID = ""
			require.NoError(t, validateNodeIdentityUpdate(current, next))
		})
	}
}
