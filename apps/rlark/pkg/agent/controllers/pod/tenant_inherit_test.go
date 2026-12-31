package pod

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// TestBuildManagementPodInheritsTenantFromTask covers the Task -> reported Pod
// derivation link. The management Pod is built from the local Kubernetes Pod,
// which carries no management tenant label, so the identity has to come from
// the owning Task. Without it the gateway would see the Pod as belonging to
// the default tenant and hide it from its real owner.
func TestBuildManagementPodInheritsTenantFromTask(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels map[string]string
		want   string
	}{
		{name: "task owned by a team", labels: map[string]string{tenant.IDLabel: "team-a"}, want: "team-a"},
		{name: "legacy task without a tenant label", want: tenant.DefaultID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{
				Name: "task", Namespace: "agent-a", UID: "task-uid", Labels: tc.labels,
			}}
			management := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(task).Build()
			r := &pushPodReconciler{c: NewPodController(base.Controller{
				ManagementClient: management, ManagementNamespace: "agent-a",
			})}
			local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
				Name: "pod", Namespace: "work", UID: "pod-uid",
			}}

			got := r.buildRLarkPodFromK8sPod(local, task)
			if value := got.Labels[tenant.IDLabel]; value != tc.want {
				t.Fatalf("Pod %s label = %q, want %q", tenant.IDLabel, value, tc.want)
			}
		})
	}
}

// TestBuildManagementPodKeepsCreatorAnnotations proves the reported Pod keeps
// the audit trail of its Task, so a tenant administrator can attribute a Pod
// that the agent created rather than a user.
func TestBuildManagementPodKeepsCreatorAnnotations(t *testing.T) {
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{
		Name: "task", Namespace: "agent-a", UID: "task-uid",
		Labels: map[string]string{tenant.IDLabel: "team-a"},
		Annotations: map[string]string{
			tenant.CreatedByAnnotation:         "u-alice",
			tenant.CreatedByUsernameAnnotation: "alice",
		},
	}}
	management := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(task).Build()
	r := &pushPodReconciler{c: NewPodController(base.Controller{
		ManagementClient: management, ManagementNamespace: "agent-a",
	})}
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "work", UID: "pod-uid"}}

	got := r.buildRLarkPodFromK8sPod(local, task)
	if value := got.Annotations[tenant.CreatedByAnnotation]; value != "u-alice" {
		t.Fatalf("Pod %s annotation = %q, want %q", tenant.CreatedByAnnotation, value, "u-alice")
	}
	if value := got.Annotations[tenant.CreatedByUsernameAnnotation]; value != "alice" {
		t.Fatalf("Pod %s annotation = %q, want %q", tenant.CreatedByUsernameAnnotation, value, "alice")
	}
}
