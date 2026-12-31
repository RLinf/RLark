package nodeplacement

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func TestJobPreflightRejectsAmbiguousGrantedNodeName(t *testing.T) {
	selector := map[string]string{"pool": "workers"}
	first := &api.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "agent-a"}}
	first.Status.ObservedNodeLabels = selector
	second := first.DeepCopy()
	second.Namespace = "agent-b"
	job := &api.Job{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{tenant.IDLabel: "te-aaaaaaaaaaaaaaaa"}}}
	job.Spec.Tasks = []api.JobTaskTemplate{{Name: "actor"}}
	job.Spec.Tasks[0].Placement.NodeSelector = selector

	err := ValidateJobWithGrants(t.Context(), clientset.NewSimpleClientset(first, second), job, map[string]bool{"worker": true})
	var rejection *JobPlacementError
	require.ErrorAs(t, err, &rejection)
	require.Equal(t, "nomatch", rejection.Reason)
	require.Zero(t, rejection.Candidates)
}

func TestJobPreflightEmptyGrantsExcludeLegacyDefaultNode(t *testing.T) {
	selector := map[string]string{"pool": "gpu"}
	node := &api.Node{ObjectMeta: metav1.ObjectMeta{Name: "gpu20", Namespace: "agent"}}
	node.Status.ObservedNodeLabels = selector
	job := &api.Job{}
	job.Spec.Tasks = []api.JobTaskTemplate{{Name: "worker"}}
	job.Spec.Tasks[0].Placement.NodeSelector = selector
	client := clientset.NewSimpleClientset(node)
	var rejection *JobPlacementError
	require.ErrorAs(t, ValidateJobWithGrants(t.Context(), client, job, map[string]bool{}), &rejection)
	require.Equal(t, "nomatch", rejection.Reason)
	require.Zero(t, rejection.Candidates)
	require.ErrorAs(t, ValidateJob(t.Context(), client, job), &rejection)
	require.Equal(t, "nocluster", rejection.Reason)
}
