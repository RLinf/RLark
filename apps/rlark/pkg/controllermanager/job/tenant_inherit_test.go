package job

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// TestBuildTaskInheritsTenantIdentity covers the Job -> Task derivation link.
// The Task is what the cluster agent turns into a Kubernetes workload, so a
// missing label here would leak the workload into the default tenant's
// namespace while the management object stayed in its owner's tenant.
func TestBuildTaskInheritsTenantIdentity(t *testing.T) {
	template := rayTaskTemplate(t, "worker", false, nil, "echo hi")

	for _, tc := range []struct {
		name     string
		labels   map[string]string
		wantTent string
	}{
		{
			name:     "labelled job",
			labels:   map[string]string{tenant.IDLabel: "team-a"},
			wantTent: "team-a",
		},
		{
			name:     "legacy job without a tenant label",
			wantTent: tenant.DefaultID,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{
				Name:   "job-tenant",
				UID:    types.UID("job-uid"),
				Labels: tc.labels,
			}}

			task := buildTask(job, template, "job-tenant-worker", "default")
			if got := task.Labels[tenant.IDLabel]; got != tc.wantTent {
				t.Fatalf("Task %s label = %q, want %q", tenant.IDLabel, got, tc.wantTent)
			}
			// The tenant label must not replace the existing parent labels.
			if got := task.Labels[jobLabel]; got == "" {
				t.Fatalf("Task lost its %s parent label", jobLabel)
			}
		})
	}
}

// TestBuildTaskInheritsCreatorAnnotations proves the derived Task keeps the
// audit trail of the Job so a tenant administrator can attribute it.
func TestBuildTaskInheritsCreatorAnnotations(t *testing.T) {
	job := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{
		Name:   "job-tenant",
		UID:    types.UID("job-uid"),
		Labels: map[string]string{tenant.IDLabel: "team-a"},
		Annotations: map[string]string{
			tenant.CreatedByAnnotation:         "u-alice",
			tenant.CreatedByUsernameAnnotation: "alice",
		},
	}}

	task := buildTask(job, rayTaskTemplate(t, "worker", false, nil, ""), "job-tenant-worker", "default")
	if got := task.Annotations[tenant.CreatedByAnnotation]; got != "u-alice" {
		t.Fatalf("Task %s annotation = %q, want %q", tenant.CreatedByAnnotation, got, "u-alice")
	}
	if got := task.Annotations[tenant.CreatedByUsernameAnnotation]; got != "alice" {
		t.Fatalf("Task %s annotation = %q, want %q", tenant.CreatedByUsernameAnnotation, got, "alice")
	}
}
