package pod

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/host"
)

func newTestSignalReconciler(c *Controller) *signalReconciler {
	return &signalReconciler{c: c, config: SignalControllerConfig{Enabled: true, OwnerKind: batchv1.SchemeGroupVersion.WithKind("Job")}}
}

func signalPod() *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "job-pod", Namespace: "work", UID: "pod-uid",
			Annotations: map[string]string{
				"rlark.io/management-task-name": "task", "rlark.io/management-task-namespace": "agent-a", "rlark.io/management-task-uid": "task-uid",
			},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: "job", UID: "job-uid", Controller: ptr.To(true)}},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:  corev1.RestartPolicyNever,
			Containers:     []corev1.Container{{Name: "main"}, {Name: "network"}, {Name: "custom-helper"}, {Name: "finished"}},
			InitContainers: []corev1.Container{{Name: "native-sidecar", RestartPolicy: ptr.To(corev1.ContainerRestartPolicyAlways)}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "main", ContainerID: "containerd://main", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}},
				{Name: "network", ContainerID: "containerd://network", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				{Name: "custom-helper", ContainerID: "containerd://custom", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				{Name: "finished", ContainerID: "containerd://finished", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}},
			},
			InitContainerStatuses: []corev1.ContainerStatus{{Name: "native-sidecar", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
		},
	}
}

func TestSignalTargets(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*corev1.Pod)
		want   []string
	}{
		{"completed main", func(*corev1.Pod) {}, []string{"network", "custom-helper"}},
		{"failed main", func(p *corev1.Pod) { p.Status.ContainerStatuses[0].State.Terminated.ExitCode = 7 }, []string{"network", "custom-helper"}},
		{"OOM main", func(p *corev1.Pod) {
			p.Status.ContainerStatuses[0].State.Terminated = &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"}
		}, []string{"network", "custom-helper"}},
		{"no Task annotations", func(p *corev1.Pod) { p.Annotations = nil }, nil},
		{"missing Task name", func(p *corev1.Pod) { delete(p.Annotations, "rlark.io/management-task-name") }, nil},
		{"missing Task namespace", func(p *corev1.Pod) { delete(p.Annotations, "rlark.io/management-task-namespace") }, nil},
		{"missing Task UID", func(p *corev1.Pod) { delete(p.Annotations, "rlark.io/management-task-uid") }, nil},
		{"no owner", func(p *corev1.Pod) { p.OwnerReferences = nil }, nil},
		{"non-controller", func(p *corev1.Pod) { p.OwnerReferences[0].Controller = ptr.To(false) }, nil},
		{"wrong group", func(p *corev1.Pod) { p.OwnerReferences[0].APIVersion = "other.io/v1" }, nil},
		{"statefulset", func(p *corev1.Pod) {
			p.OwnerReferences[0].APIVersion = "apps/v1"
			p.OwnerReferences[0].Kind = "StatefulSet"
		}, nil},
		{"deployment", func(p *corev1.Pod) {
			p.OwnerReferences[0].APIVersion = "apps/v1"
			p.OwnerReferences[0].Kind = "ReplicaSet"
		}, nil},
		{"no UID", func(p *corev1.Pod) { p.UID = "" }, nil},
		{"no owner name", func(p *corev1.Pod) { p.OwnerReferences[0].Name = "" }, nil},
		{"no owner UID", func(p *corev1.Pod) { p.OwnerReferences[0].UID = "" }, nil},
		{"on failure", func(p *corev1.Pod) { p.Spec.RestartPolicy = corev1.RestartPolicyOnFailure }, nil},
		{"always", func(p *corev1.Pod) { p.Spec.RestartPolicy = corev1.RestartPolicyAlways }, nil},
		{"deleting", func(p *corev1.Pod) { now := metav1.Now(); p.DeletionTimestamp = &now }, nil},
		{"host PID", func(p *corev1.Pod) { p.Spec.HostPID = true }, nil},
		{"shared PID", func(p *corev1.Pod) { p.Spec.ShareProcessNamespace = ptr.To(true) }, nil},
		{"private PID", func(p *corev1.Pod) { p.Spec.ShareProcessNamespace = ptr.To(false) }, []string{"network", "custom-helper"}},
		{"no main", func(p *corev1.Pod) { p.Spec.Containers[0].Name = "work" }, nil},
		{"duplicate main", func(p *corev1.Pod) { p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: "main"}) }, nil},
		{"missing main status", func(p *corev1.Pod) { p.Status.ContainerStatuses = p.Status.ContainerStatuses[1:] }, nil},
		{"main running", func(p *corev1.Pod) {
			p.Status.ContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
		}, nil},
		{"only lastState", func(p *corev1.Pod) {
			p.Status.ContainerStatuses[0].LastTerminationState = p.Status.ContainerStatuses[0].State
			p.Status.ContainerStatuses[0].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{}}
		}, nil},
		{"waiting target", func(p *corev1.Pod) {
			p.Status.ContainerStatuses[1].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{}}
		}, []string{"custom-helper"}},
		{"no target ID", func(p *corev1.Pod) { p.Status.ContainerStatuses[1].ContainerID = "" }, []string{"custom-helper"}},
		{"missing target status", func(p *corev1.Pod) {
			p.Status.ContainerStatuses = append(p.Status.ContainerStatuses[:1], p.Status.ContainerStatuses[2:]...)
		}, []string{"custom-helper"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := signalPod()
			tt.mutate(p)
			var names []string
			for _, target := range newTestSignalReconciler(nil).signalTargets(p) {
				names = append(names, target.Name)
			}
			if !reflect.DeepEqual(names, tt.want) {
				t.Fatalf("targets=%v, want %v", names, tt.want)
			}
		})
	}
}

func signalFixture(t *testing.T) (*Controller, *corev1.Pod, *batchv1.Job, *rlarkv1alpha1.Task) {
	t.Helper()
	scheme := testScheme(t)
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	pod := signalPod()
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job", Namespace: "work", UID: "job-uid", Annotations: map[string]string{}}}
	for key, value := range pod.Annotations {
		job.Annotations[key] = value
	}
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{
		Name: "task", Namespace: "agent-a", UID: "task-uid",
		Annotations: map[string]string{host.TaskClaimantAnnotation: "agent-a/Kubernetes"}, Finalizers: []string{host.TaskFinalizer},
	}}
	c := NewPodController(base.Controller{
		LocalKubeClient:     fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod, job).Build(),
		ManagementClient:    fake.NewClientBuilder().WithScheme(scheme).WithObjects(task).Build(),
		ManagementNamespace: "agent-a", AgentType: "Kubernetes",
	})
	return c, pod, job, task
}

func TestSignalOwnership(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*corev1.Pod, *batchv1.Job, *rlarkv1alpha1.Task, *Controller)
		want   bool
	}{
		{"owned", func(*corev1.Pod, *batchv1.Job, *rlarkv1alpha1.Task, *Controller) {}, true},
		{"legacy claimant", func(_ *corev1.Pod, _ *batchv1.Job, task *rlarkv1alpha1.Task, _ *Controller) {
			task.Annotations[host.TaskClaimantAnnotation] += "/legacy-domain"
		}, true},
		{"missing task identity", func(p *corev1.Pod, _ *batchv1.Job, _ *rlarkv1alpha1.Task, _ *Controller) {
			delete(p.Annotations, "rlark.io/management-task-uid")
		}, false},
		{"missing task name", func(p *corev1.Pod, _ *batchv1.Job, _ *rlarkv1alpha1.Task, _ *Controller) {
			delete(p.Annotations, "rlark.io/management-task-name")
		}, false},
		{"missing task namespace", func(p *corev1.Pod, _ *batchv1.Job, _ *rlarkv1alpha1.Task, _ *Controller) {
			delete(p.Annotations, "rlark.io/management-task-namespace")
		}, false},
		{"no owner", func(p *corev1.Pod, _ *batchv1.Job, _ *rlarkv1alpha1.Task, _ *Controller) {
			p.OwnerReferences = nil
		}, false},
		{"other Job UID", func(p *corev1.Pod, _ *batchv1.Job, _ *rlarkv1alpha1.Task, _ *Controller) {
			p.OwnerReferences[0].UID = "other"
		}, false},
		{"other Job Task", func(_ *corev1.Pod, job *batchv1.Job, _ *rlarkv1alpha1.Task, _ *Controller) {
			job.Annotations["rlark.io/management-task-name"] = "other"
		}, false},
		{"other Job Task namespace", func(_ *corev1.Pod, job *batchv1.Job, _ *rlarkv1alpha1.Task, _ *Controller) {
			job.Annotations["rlark.io/management-task-namespace"] = "other"
		}, false},
		{"other Job Task UID", func(_ *corev1.Pod, job *batchv1.Job, _ *rlarkv1alpha1.Task, _ *Controller) {
			job.Annotations["rlark.io/management-task-uid"] = "other"
		}, false},
		{"other Task UID", func(p *corev1.Pod, job *batchv1.Job, _ *rlarkv1alpha1.Task, _ *Controller) {
			p.Annotations["rlark.io/management-task-uid"] = "other"
			job.Annotations["rlark.io/management-task-uid"] = "other"
		}, false},
		{"no claimant", func(_ *corev1.Pod, _ *batchv1.Job, task *rlarkv1alpha1.Task, _ *Controller) { task.Annotations = nil }, false},
		{"incomplete claimant", func(_ *corev1.Pod, _ *batchv1.Job, task *rlarkv1alpha1.Task, _ *Controller) {
			task.Annotations[host.TaskClaimantAnnotation] = "agent-a"
		}, false},
		{"too many claimant segments", func(_ *corev1.Pod, _ *batchv1.Job, task *rlarkv1alpha1.Task, _ *Controller) {
			task.Annotations[host.TaskClaimantAnnotation] = "agent-a/Kubernetes/legacy/extra"
		}, false},
		{"other agent", func(_ *corev1.Pod, _ *batchv1.Job, task *rlarkv1alpha1.Task, _ *Controller) {
			task.Annotations[host.TaskClaimantAnnotation] = "agent-b/Kubernetes"
		}, false},
		{"other runtime", func(_ *corev1.Pod, _ *batchv1.Job, task *rlarkv1alpha1.Task, _ *Controller) {
			task.Annotations[host.TaskClaimantAnnotation] = "agent-a/Docker"
		}, false},
		{"claim without finalizer", func(_ *corev1.Pod, _ *batchv1.Job, task *rlarkv1alpha1.Task, _ *Controller) { task.Finalizers = nil }, false},
		{"empty agent scope", func(_ *corev1.Pod, _ *batchv1.Job, _ *rlarkv1alpha1.Task, c *Controller) { c.ManagementNamespace = "" }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, pod, job, task := signalFixture(t)
			tt.mutate(pod, job, task, c)
			if err := c.LocalKubeClient.Update(context.Background(), job); err != nil {
				t.Fatal(err)
			}
			if err := c.ManagementClient.Update(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			got, err := (newTestSignalReconciler(c)).ownsPod(context.Background(), pod)
			if err != nil || got != tt.want {
				t.Fatalf("owned=%v err=%v, want %v", got, err, tt.want)
			}
		})
	}
}

func TestSignalReconcileRetriesAllTargets(t *testing.T) {
	c, pod, _, _ := signalFixture(t)
	var calls []string
	failure := errors.New("kill unavailable")
	c.signalContainer = func(ctx context.Context, current *corev1.Pod, name string) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing exec timeout")
		}
		if current.UID != pod.UID {
			t.Fatal("wrong UID")
		}
		calls = append(calls, name)
		if name == "network" {
			return failure
		}
		return nil
	}
	r := newTestSignalReconciler(c)
	request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)}
	for i := 0; i < 2; i++ {
		result, err := r.Reconcile(context.Background(), request)
		if !errors.Is(err, failure) || result.RequeueAfter != 0 {
			t.Fatalf("result=%v err=%v", result, err)
		}
	}
	if !reflect.DeepEqual(calls, []string{"network", "custom-helper", "network", "custom-helper"}) {
		t.Fatalf("calls=%v", calls)
	}
	var current corev1.Pod
	if err := c.LocalKubeClient.Get(context.Background(), request.NamespacedName, &current); err != nil {
		t.Fatal(err)
	}
	if current.Status.Phase != corev1.PodRunning {
		t.Fatal("signal must not change Pod phase")
	}
}

type signalRecheckClient struct {
	client.Client
	gets   int
	change func(*corev1.Pod)
}

func (c *signalRecheckClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := c.Client.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	if pod, ok := obj.(*corev1.Pod); ok {
		c.gets++
		if c.gets > 1 {
			previous := pod.DeepCopy()
			c.change(pod)
			if !reflect.DeepEqual(previous, pod) {
				pod.ResourceVersion = previous.ResourceVersion + "-updated"
			}
		}
	}
	return nil
}

func TestSignalRechecksPodBeforeExec(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*corev1.Pod)
		want   []string
	}{
		{"replaced Pod", func(p *corev1.Pod) { p.UID = "replacement" }, nil},
		{"changed owner", func(p *corev1.Pod) { p.OwnerReferences[0].UID = "replacement-job" }, nil},
		{"changed Task", func(p *corev1.Pod) { p.Annotations["rlark.io/management-task-uid"] = "replacement-task" }, nil},
		{"changed Task name", func(p *corev1.Pod) { p.Annotations["rlark.io/management-task-name"] = "other" }, nil},
		{"changed Task namespace", func(p *corev1.Pod) { p.Annotations["rlark.io/management-task-namespace"] = "other" }, nil},
		{"deleting Pod", func(p *corev1.Pod) { now := metav1.Now(); p.DeletionTimestamp = &now }, nil},
		{"main restarted", func(p *corev1.Pod) {
			p.Status.ContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
		}, nil},
		{"shared PID", func(p *corev1.Pod) { p.Spec.ShareProcessNamespace = ptr.To(true) }, nil},
		{"target restarted", func(p *corev1.Pod) { p.Status.ContainerStatuses[1].ContainerID = "replacement-container" }, nil},
		{"target stopped", func(p *corev1.Pod) {
			p.Status.ContainerStatuses[1].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}
		}, nil},
		{"unrelated annotation", func(p *corev1.Pod) { p.Annotations["example.io/note"] = "updated" }, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, pod, _, _ := signalFixture(t)
			c.LocalKubeClient = &signalRecheckClient{Client: c.LocalKubeClient, change: tt.change}
			var calls []string
			c.signalContainer = func(_ context.Context, _ *corev1.Pod, name string) error { calls = append(calls, name); return nil }
			_, err := (newTestSignalReconciler(c)).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
			if err != nil || !reflect.DeepEqual(calls, tt.want) {
				t.Fatalf("calls=%v err=%v, want %v", calls, err, tt.want)
			}
		})
	}
}

func TestSignalDoesNotDependOnManagementPodReporting(t *testing.T) {
	c, pod, job, task := signalFixture(t)
	// A maintenance-window Pod has a reportable placement and a Task-owned Job root.
	pod.Namespace = apis.Namespace
	job.Namespace, job.Name = pod.Namespace, task.Name
	pod.OwnerReferences[0].Name = job.Name
	c.LocalKubeClient = fake.NewClientBuilder().WithScheme(c.LocalKubeClient.Scheme()).WithObjects(pod, job).Build()
	c.ManagementClient = &failingNamedGetClient{Client: c.ManagementClient, name: string(pod.UID), err: errors.New("reporting unavailable")}
	calls := 0
	c.signalContainer = func(context.Context, *corev1.Pod, string) error { calls++; return nil }
	request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)}
	result, err := (newTestSignalReconciler(c)).Reconcile(context.Background(), request)
	if err != nil || calls != 2 || result.RequeueAfter != containerSignalRetry {
		t.Fatalf("result=%v err=%v calls=%d", result, err, calls)
	}
	if _, err := (&pushPodReconciler{c: c}).Reconcile(context.Background(), request); err == nil {
		t.Fatal("expected management Pod reporting failure")
	}
}

func TestSignalReconcileStopsWhenTargetsTerminate(t *testing.T) {
	c, pod, _, _ := signalFixture(t)
	calls := 0
	c.signalContainer = func(context.Context, *corev1.Pod, string) error { calls++; return nil }
	r := newTestSignalReconciler(c)
	request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)}
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || calls != 2 || result.RequeueAfter != containerSignalRetry {
		t.Fatalf("initial reconcile=%v %v calls=%d", result, err, calls)
	}
	for i := range pod.Status.ContainerStatuses {
		pod.Status.ContainerStatuses[i].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}
	}
	if err := c.LocalKubeClient.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	result, err = r.Reconcile(context.Background(), request)
	if err != nil || calls != 2 || result.RequeueAfter != 0 {
		t.Fatalf("completed reconcile=%v %v calls=%d", result, err, calls)
	}
}

func TestSignalReconcileRejectsUnownedPod(t *testing.T) {
	c, pod, _, task := signalFixture(t)
	task.Annotations[host.TaskClaimantAnnotation] = "other/Kubernetes"
	if err := c.ManagementClient.Update(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	c.signalContainer = func(context.Context, *corev1.Pod, string) error {
		t.Fatal("must not signal another agent's Pod")
		return nil
	}
	result, err := (newTestSignalReconciler(c)).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
	if err != nil || result.RequeueAfter != 0 {
		t.Fatalf("result=%v err=%v", result, err)
	}
}

func TestSignalOwnershipUnavailable(t *testing.T) {
	for _, missing := range []string{"job", "task"} {
		t.Run(missing, func(t *testing.T) {
			c, pod, job, task := signalFixture(t)
			var err error
			if missing == "job" {
				err = c.LocalKubeClient.Delete(context.Background(), job)
			} else {
				err = c.ManagementClient.Delete(context.Background(), task)
				if err == nil {
					// The fake API keeps finalized Tasks pending deletion.
					err = c.ManagementClient.Get(context.Background(), client.ObjectKeyFromObject(task), task)
					if err == nil {
						task.Finalizers = nil
						err = c.ManagementClient.Update(context.Background(), task)
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			c.signalContainer = func(context.Context, *corev1.Pod, string) error {
				t.Fatal("must not signal without ownership")
				return nil
			}
			result, err := (newTestSignalReconciler(c)).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
			if err != nil || result.RequeueAfter != 0 {
				t.Fatalf("result=%v err=%v", result, err)
			}
		})
	}
	c, pod, _, _ := signalFixture(t)
	failure := errors.New("management Task read failed")
	c.ManagementClient = &failingGetClient{Client: c.ManagementClient, err: failure}
	c.signalContainer = func(context.Context, *corev1.Pod, string) error {
		t.Fatal("must not signal without Task verification")
		return nil
	}
	_, err := (newTestSignalReconciler(c)).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
	if !errors.Is(err, failure) {
		t.Fatalf("err=%v", err)
	}
}

func TestSignalControllerConfiguredOwner(t *testing.T) {
	kind := schema.GroupVersionKind{Group: "example.io", Version: "v1", Kind: "BatchWorkload"}
	for _, tt := range []struct {
		name      string
		ownerKind schema.GroupVersionKind
		want      int
	}{
		{"configured custom owner", kind, 2},
		{"unconfigured custom owner", batchv1.SchemeGroupVersion.WithKind("Job"), 0},
		{"empty configuration", schema.GroupVersionKind{}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, pod, _, _ := signalFixture(t)
			pod.OwnerReferences[0].APIVersion = kind.GroupVersion().String()
			pod.OwnerReferences[0].Kind = kind.Kind
			if err := c.LocalKubeClient.Update(context.Background(), pod); err != nil {
				t.Fatal(err)
			}
			workload := &unstructured.Unstructured{}
			workload.SetGroupVersionKind(kind)
			workload.SetName(pod.OwnerReferences[0].Name)
			workload.SetNamespace(pod.Namespace)
			workload.SetUID(pod.OwnerReferences[0].UID)
			workload.SetAnnotations(pod.Annotations)
			if err := c.LocalKubeClient.Create(context.Background(), workload); err != nil {
				t.Fatal(err)
			}
			calls := 0
			c.signalContainer = func(context.Context, *corev1.Pod, string) error { calls++; return nil }
			r := &signalReconciler{c: c, config: SignalControllerConfig{Enabled: true, OwnerKind: tt.ownerKind}}
			_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
			if err != nil || calls != tt.want {
				t.Fatalf("calls=%d err=%v, want %d", calls, err, tt.want)
			}
		})
	}
}

func TestSignalControllerRejectsMissingOwnerConfiguration(t *testing.T) {
	c := NewPodController(base.Controller{})
	for _, kind := range []schema.GroupVersionKind{{}, {Kind: "Job"}, {Version: "v1"}} {
		if err := c.SetupSignalController(nil, SignalControllerConfig{Enabled: true, OwnerKind: kind}); err == nil {
			t.Fatalf("must reject incomplete owner kind: %v", kind)
		}
	}
}

// Exercise the real metadata client, including full-object responses from older APIs.
func TestSignalOwnershipMetadataRead(t *testing.T) {
	for _, fullObject := range []bool{false, true} {
		t.Run(map[bool]string{false: "partial metadata", true: "full object fallback"}[fullObject], func(t *testing.T) {
			c, pod, job, _ := signalFixture(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.URL.Path != "/apis/batch/v1/namespaces/work/jobs/job" {
					t.Errorf("unexpected metadata request: %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if !strings.Contains(req.Header.Get("Accept"), "PartialObjectMetadata") {
					t.Error("request must use the metadata client")
				}
				w.Header().Set("Content-Type", "application/json")
				var response any = &metav1.PartialObjectMetadata{
					TypeMeta:   metav1.TypeMeta{APIVersion: "meta.k8s.io/v1", Kind: "PartialObjectMetadata"},
					ObjectMeta: job.ObjectMeta,
				}
				if fullObject {
					job.APIVersion, job.Kind = "batch/v1", "Job"
					response = job
				}
				if err := json.NewEncoder(w).Encode(response); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{batchv1.SchemeGroupVersion})
			mapper.Add(batchv1.SchemeGroupVersion.WithKind("Job"), meta.RESTScopeNamespace)
			var err error
			c.LocalKubeClient, err = client.New(&rest.Config{Host: server.URL}, client.Options{Scheme: c.LocalKubeClient.Scheme(), Mapper: mapper})
			if err != nil {
				t.Fatal(err)
			}
			owned, err := newTestSignalReconciler(c).ownsPod(context.Background(), pod)
			if err != nil || !owned {
				t.Fatalf("owned=%v err=%v", owned, err)
			}
		})
	}
}

func TestSignalReobservesUpdatedPod(t *testing.T) {
	c, pod, _, _ := signalFixture(t)
	local := c.LocalKubeClient
	c.LocalKubeClient = &signalRecheckClient{Client: local, change: func(p *corev1.Pod) {
		p.Annotations["example.io/note"] = "updated"
	}}
	var calls []string
	c.signalContainer = func(_ context.Context, _ *corev1.Pod, name string) error {
		calls = append(calls, name)
		return nil
	}
	r := newTestSignalReconciler(c)
	request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)}
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || len(calls) != 0 || result.RequeueAfter != containerSignalRetry {
		t.Fatalf("stale pass: result=%v err=%v calls=%v", result, err, calls)
	}
	if err := local.Get(context.Background(), request.NamespacedName, pod); err != nil {
		t.Fatal(err)
	}
	pod.Annotations["example.io/note"] = "updated"
	if err := local.Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	c.LocalKubeClient = local
	_, err = r.Reconcile(context.Background(), request)
	if err != nil || !reflect.DeepEqual(calls, []string{"network", "custom-helper"}) {
		t.Fatalf("fresh pass: err=%v calls=%v", err, calls)
	}
}

func TestSignalReobservesAfterTargetExits(t *testing.T) {
	c, pod, _, _ := signalFixture(t)
	var calls []string
	c.signalContainer = func(ctx context.Context, current *corev1.Pod, name string) error {
		calls = append(calls, name)
		if name == "network" {
			current.Status.ContainerStatuses[1].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}
			return c.LocalKubeClient.Status().Update(ctx, current)
		}
		return nil
	}
	r := newTestSignalReconciler(c)
	request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)}
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || result.RequeueAfter != containerSignalRetry || !reflect.DeepEqual(calls, []string{"network"}) {
		t.Fatalf("changed pass: result=%v err=%v calls=%v", result, err, calls)
	}
	_, err = r.Reconcile(context.Background(), request)
	if err != nil || !reflect.DeepEqual(calls, []string{"network", "custom-helper"}) {
		t.Fatalf("fresh pass: err=%v calls=%v", err, calls)
	}
}

func TestSignalRejectsForeignTaskBeforeReadingOwner(t *testing.T) {
	c, pod, _, task := signalFixture(t)
	task.Annotations[host.TaskClaimantAnnotation] = "other/Kubernetes"
	if err := c.ManagementClient.Update(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	c.LocalKubeClient = &failingGetClient{Client: c.LocalKubeClient, err: errors.New("owner API unavailable")}
	owned, err := newTestSignalReconciler(c).ownsPod(context.Background(), pod)
	if err != nil || owned {
		t.Fatalf("foreign Task must be rejected without reading owner: owned=%v err=%v", owned, err)
	}
}

func TestSignalControllerDisabled(t *testing.T) {
	c := NewPodController(base.Controller{})
	// Disabled setup needs neither a manager nor a configured owner kind.
	if err := c.SetupSignalController(nil, SignalControllerConfig{}); err != nil {
		t.Fatal(err)
	}
	r := &signalReconciler{c: c, config: SignalControllerConfig{OwnerKind: batchv1.SchemeGroupVersion.WithKind("Job")}}
	result, err := r.Reconcile(context.Background(), reconcile.Request{})
	if err != nil || result.RequeueAfter != 0 {
		t.Fatalf("disabled reconcile must not access clients: result=%v err=%v", result, err)
	}
}

func TestSignalIgnoresIncompleteTaskIdentity(t *testing.T) {
	for _, key := range []string{"", "rlark.io/management-task-name", "rlark.io/management-task-namespace", "rlark.io/management-task-uid"} {
		t.Run(key, func(t *testing.T) {
			c, pod, _, _ := signalFixture(t)
			if key == "" {
				pod.Annotations = nil
			} else {
				delete(pod.Annotations, key)
			}
			if err := c.LocalKubeClient.Update(context.Background(), pod); err != nil {
				t.Fatal(err)
			}
			c.ManagementClient = &failingGetClient{Client: c.ManagementClient, err: errors.New("must not read management Task")}
			c.signalContainer = func(context.Context, *corev1.Pod, string) error {
				t.Fatal("must not signal a Pod with incomplete Task identity")
				return nil
			}
			result, err := newTestSignalReconciler(c).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pod)})
			if err != nil || result.RequeueAfter != 0 {
				t.Fatalf("incomplete identity must be ignored without retry: result=%v err=%v", result, err)
			}
		})
	}
}
