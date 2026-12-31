package workflow

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// TestBuildJobInheritsTenantIdentity covers the Workflow -> Job derivation
// link. A Job derived from a Workflow must belong to the same tenant as the
// Workflow, because the Job controller derives Tasks from it and the gateway
// authorizes every later read against the label chain.
func TestBuildJobInheritsTenantIdentity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		labels   map[string]string
		wantTent string
	}{
		{
			name:     "labelled workflow",
			labels:   map[string]string{tenant.IDLabel: "team-a"},
			wantTent: "team-a",
		},
		{
			name: "legacy workflow without a tenant label",
			// Objects created before tenancy existed carry no label. They belong
			// to the default tenant, and their children must say so explicitly
			// instead of staying unlabelled forever.
			wantTent: tenant.DefaultID,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wf := &rlarkv1alpha1.Workflow{ObjectMeta: metav1.ObjectMeta{
				Name:   "wf-tenant",
				UID:    types.UID("workflow-uid"),
				Labels: tc.labels,
			}}

			job := buildJob(wf, rlarkv1alpha1.WorkflowJobTemplate{Name: "train"}, "wf-tenant-train")
			if got := job.Labels[tenant.IDLabel]; got != tc.wantTent {
				t.Fatalf("Job %s label = %q, want %q", tenant.IDLabel, got, tc.wantTent)
			}
		})
	}
}

// TestBuildJobInheritsCreatorAnnotations proves the derived Job carries the
// audit fields of the parent, so an operator can trace a Job that was created
// by a controller rather than directly by a user.
func TestBuildJobInheritsCreatorAnnotations(t *testing.T) {
	wf := &rlarkv1alpha1.Workflow{ObjectMeta: metav1.ObjectMeta{
		Name:   "wf-tenant",
		UID:    types.UID("workflow-uid"),
		Labels: map[string]string{tenant.IDLabel: "team-a"},
		Annotations: map[string]string{
			tenant.CreatedByAnnotation:         "u-alice",
			tenant.CreatedByUsernameAnnotation: "alice",
		},
	}}

	job := buildJob(wf, rlarkv1alpha1.WorkflowJobTemplate{Name: "train"}, "wf-tenant-train")
	if got := job.Annotations[tenant.CreatedByAnnotation]; got != "u-alice" {
		t.Fatalf("Job %s annotation = %q, want %q", tenant.CreatedByAnnotation, got, "u-alice")
	}
	if got := job.Annotations[tenant.CreatedByUsernameAnnotation]; got != "alice" {
		t.Fatalf("Job %s annotation = %q, want %q", tenant.CreatedByUsernameAnnotation, got, "alice")
	}
}
