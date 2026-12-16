package kubernetesstoreshim

import (
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/testutil/envtest"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

func TestStoreRealAPICASFencesLateObservation(t *testing.T) {
	config := envtest.Start(t)
	api, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)
	_, err = api.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "execution-control"}}, metav1.CreateOptions{})
	require.NoError(t, err)
	store, err := NewKubernetesStore(api, "execution-control")
	require.NoError(t, err)
	p, err := NewProvider(store, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	created, err := p.Apply(t.Context(), testRequest())
	require.NoError(t, err)
	stale, err := store.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	require.NotEmpty(t, stale.ResourceVersion)
	require.NoError(t, p.Delete(t.Context(), runtime.DeleteRequest{Task: testRequest().Task, Ref: created.Ref}))
	stale.Observation = &Observation{AssignmentUID: stale.Ref.UID, Version: stale.Version, ReceivedAt: time.Now(), Absent: true}
	_, err = store.Update(t.Context(), stale)
	require.Error(t, err)
	rebuilt, err := NewKubernetesStore(api, "execution-control")
	require.NoError(t, err)
	current, err := rebuilt.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	require.True(t, current.Stopped)
	require.Nil(t, current.Observation)
	node, err := NewNode(rebuilt, "b", &testAuthority{}, &testBackend{objects: make(map[string]runtime.Instance)}, time.Now)
	require.NoError(t, err)
	require.NoError(t, node.Reconcile(t.Context(), created.Ref.ID))
	cleaned, err := rebuilt.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	require.NotNil(t, cleaned.Observation)
	require.True(t, cleaned.Observation.Absent)
	provider, err := NewProvider(rebuilt, fixedPlacement("b"), "test", "Test", time.Now, time.Minute)
	require.NoError(t, err)
	_, err = provider.Apply(t.Context(), testRequest())
	require.True(t, fault.Is(err, fault.FailedPrecondition))
	mutation := cleaned
	mutation.Ref.UID = "replacement"
	mutation.Version++
	mutation.Stopped = false
	mutation.Observation = nil
	_, err = rebuilt.Update(t.Context(), mutation)
	require.True(t, fault.Is(err, fault.Conflict))
	unchanged, err := rebuilt.Get(t.Context(), created.Ref.ID)
	require.NoError(t, err)
	require.Equal(t, cleaned, unchanged)
}
