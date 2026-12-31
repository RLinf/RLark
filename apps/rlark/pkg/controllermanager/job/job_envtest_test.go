package job

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/testutil"
	rlarkenvtest "github.com/rlinf/rlark/apps/rlark/pkg/testutil/envtest"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// TestDispatchTaskAgainstAPIServer is the acceptance case for the Job half of
// the fix. A Job name is a DNS subdomain and may be far longer than the 63-byte
// label value limit, and the fake client silently accepts a label the API server
// rejects, so only a real API server can show that such a Job dispatches a Task
// at all.
//
// The same pass asserts the Gateway read path: the Gateway finds a Job's Tasks
// with a label selector, so the value the controller stored has to select the
// Task back out of the API server.
func TestDispatchTaskAgainstAPIServer(t *testing.T) {
	cfg := rlarkenvtest.Start(t)
	scheme := rlarkenvtest.Scheme(t)

	ctx := context.Background()
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatalf("build client: %v", err)
	}
	r := &Reconciler{Client: c, Scheme: scheme}

	for _, tc := range []struct {
		kind    string
		jobName string
	}{
		{kind: "short", jobName: "jo-d41977980d9b4ff5"},
		{kind: "long", jobName: testutil.LongName(t, "jo-d41977980d9b4ff5")},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			namespace := "rlark-agent-" + tc.kind
			if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}); err != nil {
				t.Fatalf("create agent namespace: %v", err)
			}
			template := validJobTaskTemplate("worker")
			job := &rlarkv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: tc.jobName},
				Spec:       rlarkv1alpha1.JobSpec{Tasks: []rlarkv1alpha1.JobTaskTemplate{template}},
			}
			if err := c.Create(ctx, job); err != nil {
				t.Fatalf("create Job: %v", err)
			}

			if _, err := r.reconcileTaskInNamespace(ctx, job, template, namespace, logr.Discard(), nil); err != nil {
				t.Fatalf("dispatch Task for a %s Job name: %v", tc.kind, err)
			}

			key := types.NamespacedName{Name: utils.ChildName(tc.jobName, template.Name), Namespace: namespace}
			var task rlarkv1alpha1.Task
			if err := c.Get(ctx, key, &task); err != nil {
				t.Fatalf("get dispatched Task: %v", err)
			}

			want := utils.ParentLabelValue(tc.jobName)
			if got := task.Labels[jobLabel]; got != want {
				t.Fatalf("Task %s = %q, want %q", jobLabel, got, want)
			}
			if got := utils.ParentName(&task, rlarkv1alpha1.GroupVersion.String(), "Job", jobLabel); got != tc.jobName {
				t.Fatalf("utils.ParentName() = %q, want the Job name %q", got, tc.jobName)
			}
			if got := task.Labels[jobUIDLabel]; got != string(job.UID) {
				t.Fatalf("Task %s = %q, want the Job UID %q", jobUIDLabel, got, job.UID)
			}
			owner := metav1.GetControllerOf(&task)
			if owner == nil || owner.Name != tc.jobName || owner.UID != job.UID {
				t.Fatalf("Task controller reference = %#v, want Job %q uid %q", owner, tc.jobName, job.UID)
			}
			if !contains(indexTaskByJob(&task), tc.jobName) {
				t.Fatalf("index keys %v do not include the Job %q, so the Job could not find its own Task",
					indexTaskByJob(&task), tc.jobName)
			}

			var tasks rlarkv1alpha1.TaskList
			if err := c.List(ctx, &tasks, client.InNamespace(namespace), client.MatchingLabels{jobLabel: want}); err != nil {
				t.Fatalf("list Tasks by label: %v", err)
			}
			if len(tasks.Items) != 1 || tasks.Items[0].Name != key.Name {
				t.Fatalf("label selector %s=%s returned %d Tasks, want only %q", jobLabel, want, len(tasks.Items), key.Name)
			}

			// A converged Task must survive the next pass untouched: an update on
			// every reconcile would make the agent re-apply the workload forever.
			if _, err := r.reconcileTaskInNamespace(ctx, job, template, namespace, logr.Discard(), nil); err != nil {
				t.Fatalf("second pass over a converged Task: %v", err)
			}
			var settled rlarkv1alpha1.Task
			if err := c.Get(ctx, key, &settled); err != nil {
				t.Fatalf("get Task after the second pass: %v", err)
			}
			if settled.ResourceVersion != task.ResourceVersion {
				t.Fatalf("second pass rewrote the Task: resourceVersion %s -> %s",
					task.ResourceVersion, settled.ResourceVersion)
			}
		})
	}
}
