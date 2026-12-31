package job

import (
	"context"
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

// TestReconcileTaskLabelsFitLabelValue dispatches a Task for a Job whose name is
// too long to be a label value. Before the fix the create was rejected by the
// API server, so the Job never produced a single Task.
func TestReconcileTaskLabelsFitLabelValue(t *testing.T) {
	for kind, jobName := range map[string]string{
		"short": "jo-d41977980d9b4ff5",
		"long":  testutil.LongName(t, "jo-d41977980d9b4ff5"),
	} {
		t.Run(kind, func(t *testing.T) {
			job := &rlarkv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: jobName, UID: types.UID("job-uid")},
				Spec:       rlarkv1alpha1.JobSpec{Tasks: []rlarkv1alpha1.JobTaskTemplate{validJobTaskTemplate("worker")}},
			}
			r, _ := reconcilerWithDefaultPlacement(t, nil)

			task, err := r.reconcileTaskInNamespace(
				context.Background(), job, validJobTaskTemplate("worker"), "default", logr.Discard(), nil)
			if err != nil {
				t.Fatalf("dispatch Task for Job %q: %v", jobName, err)
			}
			testutil.RequireValidLabels(t, task)

			if got, want := task.Labels[jobLabel], utils.ParentLabelValue(jobName); got != want {
				t.Fatalf("Task %s label = %q, want %q", jobLabel, got, want)
			}
			if task.Labels[jobLabel] == jobName {
				t.Fatalf("Task %s label holds the Job name verbatim, which does not fit every name", jobLabel)
			}
			// The label is a digest, so the name has to stay readable somewhere.
			if got := utils.ParentName(task, rlarkv1alpha1.GroupVersion.String(), "Job", jobLabel); got != jobName {
				t.Fatalf("utils.ParentName() = %q, want the Job name %q", got, jobName)
			}
			if got := task.Labels[jobUIDLabel]; got != string(job.UID) {
				t.Fatalf("Task %s label = %q, want the Job UID %q", jobUIDLabel, got, job.UID)
			}
			if owner := metav1.GetControllerOf(task); owner == nil || owner.UID != job.UID {
				t.Fatalf("Task is not controlled by the Job: %#v", task.OwnerReferences)
			}

			// The label value may be a digest, so the index key has to come from
			// the owner reference for the Job to find its own Tasks by name.
			if keys := indexTaskByJob(task); !contains(keys, jobName) {
				t.Fatalf("Task index keys %v do not contain Job name %q", keys, jobName)
			}
			tasks, err := r.listJobTasks(context.Background(), job)
			if err != nil {
				t.Fatalf("list Tasks for Job %q: %v", jobName, err)
			}
			if len(tasks) != 1 || tasks[0].Name != task.Name {
				t.Fatalf("Job found %d of its own Tasks, want 1", len(tasks))
			}

			decision, err := utils.ClassifyChild(task, jobParentRef(job), "worker")
			if err != nil {
				t.Fatalf("classify dispatched Task: %v", err)
			}
			if decision.Legacy() {
				t.Fatalf("freshly dispatched Task classified as legacy: %#v", decision)
			}
		})
	}
}

// TestAdoptTaskUnderLongJobName covers the adoption path for a Task that
// predates the ownership annotations. Under a long Job name the Task cannot
// carry the Job label either, because the API server would have rejected it, so
// the controller OwnerReference is the only evidence adoption can start from.
func TestAdoptTaskUnderLongJobName(t *testing.T) {
	jobName := testutil.LongName(t, "jo-d41977980d9b4ff5")
	job := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: jobName, UID: types.UID("job-uid")}}
	scheme := jobTestScheme(t)

	legacy := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{
		Name:      utils.ChildName(jobName, "worker"),
		Namespace: "rlark-agent-a",
	}}
	if err := ctrl.SetControllerReference(job, legacy, scheme); err != nil {
		t.Fatalf("seed legacy Task: %v", err)
	}

	c := jobTestClientBuilder(scheme).WithObjects(job, legacy).Build()
	r := &Reconciler{Client: c, Scheme: scheme}

	if err := r.ensureTaskOwnership(context.Background(), job, "worker", legacy); err != nil {
		t.Fatalf("adopt legacy Task: %v", err)
	}

	adopted := &rlarkv1alpha1.Task{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(legacy), adopted); err != nil {
		t.Fatalf("read adopted Task: %v", err)
	}
	testutil.RequireValidLabels(t, adopted)
	if got, want := adopted.Labels[jobLabel], utils.ParentLabelValue(jobName); got != want {
		t.Fatalf("adopted Task %s label = %q, want %q", jobLabel, got, want)
	}
	if adopted.Annotations[utils.ParentUIDAnnotation] != string(job.UID) {
		t.Fatalf("adopted Task is missing the parent UID annotation: %v", adopted.Annotations)
	}

	if got := utils.ParentName(adopted, rlarkv1alpha1.GroupVersion.String(), "Job", jobLabel); got != jobName {
		t.Fatalf("utils.ParentName() on the adopted Task = %q, want the Job name %q", got, jobName)
	}

	decision, err := utils.ClassifyChild(adopted, jobParentRef(job), "worker")
	if err != nil {
		t.Fatalf("classify adopted Task: %v", err)
	}
	if decision.Legacy() {
		t.Fatalf("adoption did not complete, Task is still legacy: %#v", decision)
	}

	// Adoption is a one-shot migration. A later pass over the same Task has to
	// recognise the digest label plus the name annotation as its own writes and
	// leave the object alone, otherwise every reconcile rewrites it forever.
	if err := r.ensureTaskOwnership(context.Background(), job, "worker", adopted.DeepCopy()); err != nil {
		t.Fatalf("second ownership pass over the adopted Task: %v", err)
	}
	settled := &rlarkv1alpha1.Task{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(legacy), settled); err != nil {
		t.Fatalf("read Task after the second ownership pass: %v", err)
	}
	if settled.ResourceVersion != adopted.ResourceVersion {
		t.Fatalf("second ownership pass rewrote the Task: resourceVersion %q -> %q",
			adopted.ResourceVersion, settled.ResourceVersion)
	}
}

// TestConvergeMetadataOnOwnedTaskFromEarlierControlPlane covers the Task an
// upgrade leaves behind: an earlier control plane already wrote a complete
// owner reference and the ownership annotations, so the Task is owned rather
// than legacy, yet its name label is the verbatim name and it carries neither
// the Job UID label nor the parent-name annotation. Proven ownership used to be
// taken as proof of the current format, so the Task was skipped and stayed
// invisible to every reader that selects by Job UID.
func TestConvergeMetadataOnOwnedTaskFromEarlierControlPlane(t *testing.T) {
	const jobName = "jo-d41977980d9b4ff5"
	job := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: jobName, UID: types.UID("job-uid")}}
	scheme := jobTestScheme(t)

	stale := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{
		Name:      utils.ChildName(jobName, "worker"),
		Namespace: "rlark-agent-a",
		// The verbatim name is what an earlier control plane stored, and it is
		// a valid label value for this short name, so nothing forces a rewrite.
		Labels: map[string]string{jobLabel: jobName},
		Annotations: map[string]string{
			utils.ParentUIDAnnotation:     string(job.UID),
			utils.ChildTemplateAnnotation: "worker",
		},
	}}
	if err := ctrl.SetControllerReference(job, stale, scheme); err != nil {
		t.Fatalf("seed Task from an earlier control plane: %v", err)
	}

	// The precondition the regression depends on: this Task is already owned,
	// so an ownership-gated backfill never runs for it.
	decision, err := utils.ClassifyChild(stale, jobParentRef(job), "worker")
	if err != nil {
		t.Fatalf("classify seeded Task: %v", err)
	}
	if decision.Legacy() {
		t.Fatalf("seeded Task is legacy, which does not reproduce the upgrade case: %#v", decision)
	}

	c := jobTestClientBuilder(scheme).WithObjects(job, stale).Build()
	r := &Reconciler{Client: c, Scheme: scheme}

	if err := r.ensureTaskOwnership(context.Background(), job, "worker", stale.DeepCopy()); err != nil {
		t.Fatalf("converge Task metadata: %v", err)
	}

	converged := &rlarkv1alpha1.Task{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(stale), converged); err != nil {
		t.Fatalf("read converged Task: %v", err)
	}
	testutil.RequireValidLabels(t, converged)
	if got, want := converged.Labels[jobLabel], utils.ParentLabelValue(jobName); got != want {
		t.Fatalf("converged Task %s label = %q, want the digest %q", jobLabel, got, want)
	}
	if got := converged.Labels[jobUIDLabel]; got != string(job.UID) {
		t.Fatalf("converged Task %s label = %q, want the Job UID %q", jobUIDLabel, got, job.UID)
	}
	if got := utils.ParentName(converged, rlarkv1alpha1.GroupVersion.String(), "Job", jobLabel); got != jobName {
		t.Fatalf("utils.ParentName() on the converged Task = %q, want the Job name %q", got, jobName)
	}

	// The Job has to find the Task through the selector its readers use, which
	// is the retrieval the stale label broke.
	tasks, err := r.listJobTasks(context.Background(), job)
	if err != nil {
		t.Fatalf("list Tasks for Job %q: %v", jobName, err)
	}
	if len(tasks) != 1 || tasks[0].Name != stale.Name {
		t.Fatalf("Job found %d of its own Tasks after convergence, want 1", len(tasks))
	}

	// Convergence is idempotent: once the Task holds the canonical metadata, a
	// later reconcile must not write it again.
	if err := r.ensureTaskOwnership(context.Background(), job, "worker", converged.DeepCopy()); err != nil {
		t.Fatalf("second convergence pass: %v", err)
	}
	settledAgain := &rlarkv1alpha1.Task{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(stale), settledAgain); err != nil {
		t.Fatalf("read Task after the second convergence pass: %v", err)
	}
	if settledAgain.ResourceVersion != converged.ResourceVersion {
		t.Fatalf("second convergence pass rewrote the Task: resourceVersion %q -> %q",
			converged.ResourceVersion, settledAgain.ResourceVersion)
	}
}
