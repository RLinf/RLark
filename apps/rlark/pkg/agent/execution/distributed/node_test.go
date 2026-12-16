package distributed

import (
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/stretchr/testify/require"
)

func TestBackendObservationProjectionDoesNotMutateSource(t *testing.T) {
	a := Assignment{Task: runtime.TaskIdentity{ObjectUID: "task"}, Ref: runtime.ObjectRef{RuntimeID: "test", UID: "assignment"}, Version: 1}
	source := Observation{Instances: []runtime.Instance{{Ref: runtime.InstanceRef{UID: "instance"}}}}
	projected, err := normalizeBackendObservation(a, source)
	require.NoError(t, err)
	require.Equal(t, a.Task, projected.Instances[0].Task)
	require.Equal(t, a.Ref, projected.Instances[0].Ref.Parent)
	require.Equal(t, a.Ref.RuntimeID, projected.Instances[0].Ref.RuntimeID)
	require.Zero(t, source.Instances[0].Task)
	require.Zero(t, source.Instances[0].Ref.Parent)
	require.Empty(t, source.Instances[0].Ref.RuntimeID)

	// Already normalized identities are accepted without rewriting their meaning.
	projected.AssignmentUID, projected.Version = a.Ref.UID, a.Version
	again, err := normalizeBackendObservation(a, projected)
	require.NoError(t, err)
	require.Equal(t, projected, again)
}
