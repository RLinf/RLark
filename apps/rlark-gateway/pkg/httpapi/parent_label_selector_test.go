package httpapi

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"

	listerv1alpha1 "github.com/rlinf/rlark/api/kubeclients/listers/rlark.io/v1alpha1"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/testutil"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// writtenTaskLabels reproduces the Task labels the Job controller writes. The
// writers derive the value through utils.ParentLabelValue, so a reader that
// formats the raw name instead matches nothing for a long parent name.
func writtenTaskLabels(jobName string) map[string]string {
	return map[string]string{taskJobLabel: utils.ParentLabelValue(jobName)}
}

// writtenPodLabels reproduces the rlark Pod labels the Agent writes.
func writtenPodLabels(taskName string) map[string]string {
	return map[string]string{rlarkv1alpha1.PodLabelTaskName: utils.ParentLabelValue(taskName)}
}

func drainStoppedTask(t *testing.T, job *rlarkv1alpha1.Job, name string) *rlarkv1alpha1.Task {
	t.Helper()
	task := &rlarkv1alpha1.Task{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "rlark-agent-a",
			Labels:    writtenTaskLabels(job.Name),
			Annotations: map[string]string{
				rlarkv1alpha1.ClusterStoppedAnnotation:   "true",
				rlarkv1alpha1.NodeDrainStoppedAnnotation: "node-a",
			},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: rlarkv1alpha1.GroupVersion.String(),
				Kind:       "Job",
				Name:       job.Name,
				UID:        job.UID,
				Controller: utils.Ptr(true),
			}},
		},
	}
	testutil.RequireValidLabels(t, task)
	return task
}

// TestTaskJobSelectorFindsControllerWrittenTasks pairs the Job controller's
// write of rlinf.io/job with the Gateway reads of it. A long Job name is
// recorded as a digest, so the two sides only meet if the reader derives the
// value the same way.
func TestTaskJobSelectorFindsControllerWrittenTasks(t *testing.T) {
	t.Parallel()

	for kind, jobName := range map[string]string{
		"short": "jo-d41977980d9b4ff5",
		"long":  testutil.LongName(t, "jo-d41977980d9b4ff5"),
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			job := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: jobName, UID: types.UID("job-uid")}}
			other := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: jobName + "-other", UID: types.UID("other-uid")}}
			task := drainStoppedTask(t, job, "task-a")
			foreign := drainStoppedTask(t, other, "task-b")
			client := clientset.NewSimpleClientset(task, foreign)

			stopped, err := clusterDrainStoppedTasksForJob(context.Background(), client, job)
			if err != nil {
				t.Fatalf("cluster drain stopped tasks: %v", err)
			}
			if len(stopped) != 1 || stopped[0].Name != "task-a" {
				t.Fatalf("cluster drain selector matched %d tasks, want only task-a: %+v", len(stopped), stopped)
			}

			stopped, err = nodeDrainStoppedTasksForJob(context.Background(), client, job)
			if err != nil {
				t.Fatalf("node drain stopped tasks: %v", err)
			}
			if len(stopped) != 1 || stopped[0].Name != "task-a" {
				t.Fatalf("node drain selector matched %d tasks, want only task-a: %+v", len(stopped), stopped)
			}

			tasks, err := listJobTasks(context.Background(), client, jobName)
			if err != nil {
				t.Fatalf("list tasks of job: %v", err)
			}
			if len(tasks) != 1 || tasks[0].Name != "task-a" {
				t.Fatalf("job log read matched %d tasks, want only task-a", len(tasks))
			}
		})
	}
}

// TestGatewayReadsCoverLegacyPlaintextLabels covers the objects written before
// the parent label became a digest. Their label still holds the verbatim name,
// and only a short name could ever have been stored that way, so a read has to
// answer from both forms at once and report every object exactly once.
func TestGatewayReadsCoverLegacyPlaintextLabels(t *testing.T) {
	t.Parallel()

	const jobName = "jo-d41977980d9b4ff5"
	job := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: jobName, UID: types.UID("job-uid")}}
	other := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: jobName + "-other", UID: types.UID("other-uid")}}

	migrated := drainStoppedTask(t, job, "task-a")
	legacy := drainStoppedTask(t, job, "task-legacy")
	legacy.Labels[taskJobLabel] = jobName
	foreign := drainStoppedTask(t, other, "task-b")
	testutil.RequireValidLabels(t, legacy)

	client := clientset.NewSimpleClientset(migrated, legacy, foreign)

	tasks, err := listJobTasks(context.Background(), client, jobName)
	if err != nil {
		t.Fatalf("list tasks of job: %v", err)
	}
	seen := make(map[string]int, len(tasks))
	for _, task := range tasks {
		seen[task.Name]++
	}
	want := map[string]int{"task-a": 1, "task-legacy": 1}
	if len(seen) != len(want) {
		t.Fatalf("read returned %v, want each of %v exactly once", seen, want)
	}
	for name, count := range want {
		if seen[name] != count {
			t.Fatalf("read returned %v, want each of %v exactly once", seen, want)
		}
	}

	stopped, err := clusterDrainStoppedTasksForJob(context.Background(), client, job)
	if err != nil {
		t.Fatalf("cluster drain stopped tasks: %v", err)
	}
	if len(stopped) != 2 {
		t.Fatalf("cluster drain read matched %d tasks, want the migrated and the legacy one", len(stopped))
	}
}

// TestPodTaskNameSelectorFindsAgentWrittenPods pairs the Agent's write of
// rlark.io/task-name with the Gateway reads of it. A Task name is
// "<job name>-<template name>", so it outgrows a label value long before the Job
// name does.
func TestPodTaskNameSelectorFindsAgentWrittenPods(t *testing.T) {
	t.Parallel()

	for kind, taskName := range map[string]string{
		"short": "jo-d41977980d9b4ff5-worker",
		"long":  testutil.LongName(t, "jo-d41977980d9b4ff5") + "-worker",
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			pod := &rlarkv1alpha1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "pod-a", Namespace: "rlark-agent-a", Labels: writtenPodLabels(taskName)},
				Spec:       rlarkv1alpha1.PodSpec{PodName: "local-a", PodNamespace: "default"},
				Status:     rlarkv1alpha1.PodStatus{Phase: rlarkv1alpha1.PodPhaseRunning},
			}
			foreign := &rlarkv1alpha1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "pod-b", Namespace: "rlark-agent-a", Labels: writtenPodLabels(taskName + "-other")},
				Spec:       rlarkv1alpha1.PodSpec{PodName: "local-b", PodNamespace: "default"},
				Status:     rlarkv1alpha1.PodStatus{Phase: rlarkv1alpha1.PodPhaseRunning},
			}

			client := clientset.NewSimpleClientset(pod, foreign)
			testutil.RequireValidLabels(t, pod)
			testutil.RequireValidLabels(t, foreign)
			pods, err := listTaskPods(context.Background(), client, "rlark-agent-a", taskName)
			if err != nil {
				t.Fatalf("list pods of task: %v", err)
			}
			if len(pods) != 1 || pods[0].Name != "pod-a" {
				t.Fatalf("task name read matched %d pods, want only pod-a", len(pods))
			}

			indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
			for _, obj := range []*rlarkv1alpha1.Pod{pod, foreign} {
				if err := indexer.Add(obj); err != nil {
					t.Fatalf("seed pod indexer: %v", err)
				}
			}
			gateway := &Gateway{podLister: listerv1alpha1.NewPodLister(indexer)}
			found, err := gateway.findPodForTask(context.Background(), taskName)
			if err != nil {
				t.Fatalf("find pod for task: %v", err)
			}
			if found.Name != "pod-a" {
				t.Fatalf("find pod for task returned %q, want pod-a", found.Name)
			}
		})
	}
}
