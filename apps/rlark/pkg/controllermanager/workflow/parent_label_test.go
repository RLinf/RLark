package workflow

import (
	"context"
	"slices"
	"testing"

	"github.com/go-logr/logr"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/testutil"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// TestReconcileJobLabelsFitLabelValue creates a Job for a Workflow whose name is
// too long to be a label value. Before the fix the create was rejected by the
// API server, so the Workflow never started a single Job.
func TestReconcileJobLabelsFitLabelValue(t *testing.T) {
	for kind, workflowName := range map[string]string{
		"short": "wf-d41977980d9b4ff5",
		"long":  testutil.LongName(t, "wf-d41977980d9b4ff5"),
	} {
		t.Run(kind, func(t *testing.T) {
			wf := &rlarkv1alpha1.Workflow{ObjectMeta: metav1.ObjectMeta{Name: workflowName, UID: types.UID("workflow-uid")}}
			scheme := workflowTestScheme(t)
			c := workflowTestClientBuilder(scheme).WithObjects(wf).Build()
			r := &Reconciler{Client: c, Scheme: scheme}

			job, err := r.reconcileJob(
				context.Background(), wf, rlarkv1alpha1.WorkflowJobTemplate{Name: "train"}, logr.Discard())
			if err != nil {
				t.Fatalf("create Job for Workflow %q: %v", workflowName, err)
			}
			testutil.RequireValidLabels(t, job)

			if got, want := job.Labels[workflowLabel], utils.ParentLabelValue(workflowName); got != want {
				t.Fatalf("Job %s label = %q, want %q", workflowLabel, got, want)
			}
			if job.Labels[workflowLabel] == workflowName {
				t.Fatalf("Job %s label holds the Workflow name verbatim, which does not fit every name", workflowLabel)
			}
			// The label is a digest, so the name has to stay readable somewhere.
			if got := utils.ParentName(job, rlarkv1alpha1.GroupVersion.String(), "Workflow", workflowLabel); got != workflowName {
				t.Fatalf("utils.ParentName() = %q, want the Workflow name %q", got, workflowName)
			}
			if owner := metav1.GetControllerOf(job); owner == nil || owner.UID != wf.UID {
				t.Fatalf("Job is not controlled by the Workflow: %#v", job.OwnerReferences)
			}

			// The label value may be a digest, so the index key has to come from
			// the owner reference for the Workflow to find its own Jobs by name.
			if keys := indexJobByWorkflow(job); !slices.Contains(keys, workflowName) {
				t.Fatalf("Job index keys %v do not contain Workflow name %q", keys, workflowName)
			}
			jobs, err := r.listWorkflowJobs(context.Background(), wf)
			if err != nil {
				t.Fatalf("list Jobs for Workflow %q: %v", workflowName, err)
			}
			if len(jobs.Items) != 1 || jobs.Items[0].Name != job.Name {
				t.Fatalf("Workflow found %d of its own Jobs, want 1", len(jobs.Items))
			}

			decision, err := utils.ClassifyChild(job, workflowParentRef(wf), "train")
			if err != nil {
				t.Fatalf("classify created Job: %v", err)
			}
			if decision.Legacy() {
				t.Fatalf("freshly created Job classified as legacy: %#v", decision)
			}
		})
	}
}

// TestAdoptJobUnderLongWorkflowName covers the adoption path for a Job that
// predates the ownership annotations. Under a long Workflow name the Job cannot
// carry the Workflow label either, because the API server would have rejected
// it, so the controller OwnerReference is the only evidence adoption can start
// from.
func TestAdoptJobUnderLongWorkflowName(t *testing.T) {
	workflowName := testutil.LongName(t, "wf-d41977980d9b4ff5")
	wf := &rlarkv1alpha1.Workflow{ObjectMeta: metav1.ObjectMeta{Name: workflowName, UID: types.UID("workflow-uid")}}
	scheme := workflowTestScheme(t)

	legacy := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: utils.ChildName(workflowName, "train")}}
	if err := ctrl.SetControllerReference(wf, legacy, scheme); err != nil {
		t.Fatalf("seed legacy Job: %v", err)
	}

	c := workflowTestClientBuilder(scheme).WithObjects(wf, legacy).Build()
	r := &Reconciler{Client: c, Scheme: scheme}

	if err := r.ensureJobOwnership(context.Background(), wf, "train", legacy); err != nil {
		t.Fatalf("adopt legacy Job: %v", err)
	}

	adopted := &rlarkv1alpha1.Job{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(legacy), adopted); err != nil {
		t.Fatalf("read adopted Job: %v", err)
	}
	testutil.RequireValidLabels(t, adopted)
	if got, want := adopted.Labels[workflowLabel], utils.ParentLabelValue(workflowName); got != want {
		t.Fatalf("adopted Job %s label = %q, want %q", workflowLabel, got, want)
	}
	if adopted.Annotations[utils.ParentUIDAnnotation] != string(wf.UID) {
		t.Fatalf("adopted Job is missing the parent UID annotation: %v", adopted.Annotations)
	}
	if got := utils.ParentName(adopted, rlarkv1alpha1.GroupVersion.String(), "Workflow", workflowLabel); got != workflowName {
		t.Fatalf("utils.ParentName() on the adopted Job = %q, want the Workflow name %q", got, workflowName)
	}

	decision, err := utils.ClassifyChild(adopted, workflowParentRef(wf), "train")
	if err != nil {
		t.Fatalf("classify adopted Job: %v", err)
	}
	if decision.Legacy() {
		t.Fatalf("adoption did not complete, Job is still legacy: %#v", decision)
	}

	// Adoption is a one-shot migration. A later pass over the same Job has to
	// recognise the digest label plus the name annotation as its own writes and
	// leave the object alone, otherwise every reconcile rewrites it forever.
	if err := r.ensureJobOwnership(context.Background(), wf, "train", adopted.DeepCopy()); err != nil {
		t.Fatalf("second ownership pass over the adopted Job: %v", err)
	}
	settled := &rlarkv1alpha1.Job{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(legacy), settled); err != nil {
		t.Fatalf("read Job after the second ownership pass: %v", err)
	}
	if settled.ResourceVersion != adopted.ResourceVersion {
		t.Fatalf("second ownership pass rewrote the Job: resourceVersion %q -> %q",
			adopted.ResourceVersion, settled.ResourceVersion)
	}
}

// TestConvergeMetadataOnOwnedJobFromEarlierControlPlane covers the Job an
// upgrade leaves behind: the owner reference and the ownership annotations are
// already complete, so the Job is owned rather than legacy, yet its name label
// still holds the verbatim Workflow name and the parent-name annotation is
// absent. Proven ownership used to be taken as proof of the current format, so
// the Job was skipped and the prune path's selector no longer matched it.
func TestConvergeMetadataOnOwnedJobFromEarlierControlPlane(t *testing.T) {
	const workflowName = "wf-d41977980d9b4ff5"
	wf := &rlarkv1alpha1.Workflow{ObjectMeta: metav1.ObjectMeta{Name: workflowName, UID: types.UID("workflow-uid")}}
	scheme := workflowTestScheme(t)

	stale := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: utils.ChildName(workflowName, "train"),
		// The verbatim name is a valid label value for this short name, so
		// nothing about the stored value forces a rewrite on its own.
		Labels: map[string]string{workflowLabel: workflowName},
		Annotations: map[string]string{
			utils.ParentUIDAnnotation:     string(wf.UID),
			utils.ChildTemplateAnnotation: "train",
		},
	}}
	if err := ctrl.SetControllerReference(wf, stale, scheme); err != nil {
		t.Fatalf("seed Job from an earlier control plane: %v", err)
	}

	// The precondition the regression depends on: this Job is already owned, so
	// an ownership-gated backfill never runs for it.
	decision, err := utils.ClassifyChild(stale, workflowParentRef(wf), "train")
	if err != nil {
		t.Fatalf("classify seeded Job: %v", err)
	}
	if decision.Legacy() {
		t.Fatalf("seeded Job is legacy, which does not reproduce the upgrade case: %#v", decision)
	}

	c := workflowTestClientBuilder(scheme).WithObjects(wf, stale).Build()
	r := &Reconciler{Client: c, Scheme: scheme}

	if err := r.ensureJobOwnership(context.Background(), wf, "train", stale.DeepCopy()); err != nil {
		t.Fatalf("converge Job metadata: %v", err)
	}

	converged := &rlarkv1alpha1.Job{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(stale), converged); err != nil {
		t.Fatalf("read converged Job: %v", err)
	}
	testutil.RequireValidLabels(t, converged)
	if got, want := converged.Labels[workflowLabel], utils.ParentLabelValue(workflowName); got != want {
		t.Fatalf("converged Job %s label = %q, want the digest %q", workflowLabel, got, want)
	}
	if got := utils.ParentName(converged, rlarkv1alpha1.GroupVersion.String(), "Workflow", workflowLabel); got != workflowName {
		t.Fatalf("utils.ParentName() on the converged Job = %q, want the Workflow name %q", got, workflowName)
	}

	// The Workflow has to find the Job through the selector the prune path
	// lists with, which is the retrieval the stale label broke.
	jobs, err := r.listWorkflowJobs(context.Background(), wf)
	if err != nil {
		t.Fatalf("list Jobs for Workflow %q: %v", workflowName, err)
	}
	if len(jobs.Items) != 1 || jobs.Items[0].Name != stale.Name {
		t.Fatalf("Workflow found %d of its own Jobs after convergence, want 1", len(jobs.Items))
	}

	// Convergence is idempotent: once the Job holds the canonical metadata, a
	// later reconcile must not write it again.
	if err := r.ensureJobOwnership(context.Background(), wf, "train", converged.DeepCopy()); err != nil {
		t.Fatalf("second convergence pass: %v", err)
	}
	settledAgain := &rlarkv1alpha1.Job{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(stale), settledAgain); err != nil {
		t.Fatalf("read Job after the second convergence pass: %v", err)
	}
	if settledAgain.ResourceVersion != converged.ResourceVersion {
		t.Fatalf("second convergence pass rewrote the Job: resourceVersion %q -> %q",
			converged.ResourceVersion, settledAgain.ResourceVersion)
	}
}
