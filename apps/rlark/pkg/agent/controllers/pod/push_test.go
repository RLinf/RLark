package pod

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/testutil"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

type countingClient struct {
	client.Client
	patches       int
	statusPatches int
}

type failingGetClient struct {
	client.Client
	err error
}

type failingNamedGetClient struct {
	client.Client
	name string
	err  error
}

type failingDeleteClient struct {
	client.Client
	failName string
}

func (c *failingDeleteClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if obj.GetName() == c.failName {
		return errors.New("management delete failed")
	}
	return c.Client.Delete(ctx, obj, opts...)
}

func (c *failingGetClient) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return c.err
}

func (c *failingNamedGetClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if key.Name == c.name {
		return c.err
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func TestExtractAliases(t *testing.T) {
	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected []string
	}{
		{
			name:     "no annotation",
			pod:      &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod"}},
			expected: nil,
		},
		{
			name: "single alias",
			pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
				Name:        "pod",
				Annotations: map[string]string{rlarkv1alpha1.PodAliasesAnnotation: "head-0"},
			}},
			expected: []string{"head-0"},
		},
		{
			name: "multiple aliases",
			pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
				Name:        "pod",
				Annotations: map[string]string{rlarkv1alpha1.PodAliasesAnnotation: "head-0, primary, leader"},
			}},
			expected: []string{"head-0", "primary", "leader"},
		},
		{
			name: "aliases with extra spaces",
			pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
				Name:        "pod",
				Annotations: map[string]string{rlarkv1alpha1.PodAliasesAnnotation: " head-0 , primary "},
			}},
			expected: []string{"head-0", "primary"},
		},
		{
			name: "empty alias in list",
			pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
				Name:        "pod",
				Annotations: map[string]string{rlarkv1alpha1.PodAliasesAnnotation: "head-0,,primary,"},
			}},
			expected: []string{"head-0", "primary"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractAliases(tt.pod)
			if len(got) != len(tt.expected) {
				t.Errorf("extractAliases() = %v, want %v", got, tt.expected)
			}
			for i := range got {
				if got[i] != tt.expected[i] {
					t.Errorf("extractAliases()[%d] = %q, want %q", i, got[i], tt.expected[i])
				}
			}
		})
	}
}

func (c *countingClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	c.patches++
	return c.Client.Patch(ctx, obj, patch, opts...)
}

func TestBuildManagementPodIdentityOwnerAndUnknown(t *testing.T) {
	scheme := testScheme(t)
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "agent-a", UID: "task-uid"}, Spec: rlarkv1alpha1.TaskSpec{Placement: rlarkv1alpha1.TaskPlacementSpec{}}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(task).Build()
	r := &pushPodReconciler{c: NewPodController(base.Controller{ManagementClient: management, ManagementNamespace: "agent-a"})}
	local := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "work", UID: "pod-uid", Annotations: map[string]string{"rlark.io/management-task-domain": "domain-a"}},
		Status:     corev1.PodStatus{Phase: corev1.PodUnknown},
	}

	got := r.buildRLarkPodFromK8sPod(local, task)
	for key, want := range map[string]string{
		rlarkv1alpha1.PodLabelTaskName:          utils.ParentLabelValue("task"),
		rlarkv1alpha1.PodLabelTaskUID:           "task-uid",
		rlarkv1alpha1.PodLabelLocalPodName:      utils.ParentLabelValue("pod"),
		rlarkv1alpha1.PodLabelLocalPodNamespace: "work",
		rlarkv1alpha1.PodLabelLocalPodUID:       "pod-uid",
		rlarkv1alpha1.PodLabelAgentScope:        "agent-a",
	} {
		if got.Labels[key] != want {
			t.Errorf("label %s = %q, want %q", key, got.Labels[key], want)
		}
	}
	// Digested labels only locate candidates, so the verbatim names have to be
	// readable from annotations.
	for key, want := range map[string]string{
		utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelTaskName):     "task",
		utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelLocalPodName): "pod",
		utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelDomain):       "domain-a",
	} {
		if got.Annotations[key] != want {
			t.Errorf("annotation %s = %q, want %q", key, got.Annotations[key], want)
		}
	}
	if _, ok := got.Labels[rlarkv1alpha1.PodLabelDomain]; ok {
		t.Errorf("domain must not be copied into a label: %v", got.Labels)
	}
	if got.Spec.Domain != "domain-a" {
		t.Errorf("spec domain = %q, want domain-a", got.Spec.Domain)
	}
	if got.Status.Phase != rlarkv1alpha1.PodPhaseUnknown {
		t.Errorf("phase = %q, want Unknown", got.Status.Phase)
	}
	if len(got.OwnerReferences) != 1 || got.OwnerReferences[0].UID != task.UID {
		t.Fatalf("owner references = %+v, want verified Task", got.OwnerReferences)
	}

}

func TestLegacyManagementPodBackfillPreservesMetadata(t *testing.T) {
	scheme := testScheme(t)
	legacy := &rlarkv1alpha1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "pod-uid", Namespace: "agent-a",
		Labels: map[string]string{"other.io/label": "keep"}, Annotations: map[string]string{"other.io/annotation": "keep"},
	}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(legacy).Build()
	r := &pushPodReconciler{c: NewPodController(base.Controller{ManagementClient: management, ManagementNamespace: "agent-a"})}
	desired := legacy.DeepCopy()
	desired.Labels = map[string]string{rlarkv1alpha1.PodLabelLocalPodUID: "pod-uid", rlarkv1alpha1.PodLabelAgentScope: "agent-a"}
	desired.Annotations = nil

	if _, err := r.updateManagementPod(context.Background(), logr.Discard(), desired); err != nil {
		t.Fatal(err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(legacy), &got); err != nil {
		t.Fatal(err)
	}
	if got.Labels["other.io/label"] != "keep" || got.Annotations["other.io/annotation"] != "keep" ||
		got.Labels[rlarkv1alpha1.PodLabelLocalPodUID] != "pod-uid" {
		t.Fatalf("metadata was not preserved/backfilled: labels=%v annotations=%v", got.Labels, got.Annotations)
	}
}

// TestUpdateManagementPodAcceptsVerbatimNameLabels covers a Pod written before
// the name labels became digests. Its labels still hold the names verbatim while
// the desired object carries their digests, and the Agent has to keep updating
// it instead of reporting a conflict forever.
func TestUpdateManagementPodAcceptsVerbatimNameLabels(t *testing.T) {
	scheme := testScheme(t)
	existing := &rlarkv1alpha1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-uid", Namespace: "agent-a", Labels: map[string]string{
			rlarkv1alpha1.PodLabelLocalPodUID:  "pod-uid",
			rlarkv1alpha1.PodLabelLocalPodName: "pod",
			rlarkv1alpha1.PodLabelTaskName:     "task",
			rlarkv1alpha1.PodLabelTaskUID:      "task-uid",
		}},
		Spec: rlarkv1alpha1.PodSpec{PodName: "pod", PodNamespace: "work", TaskName: "task", TaskNamespace: "agent-a"},
	}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(existing).Build()
	r := &pushPodReconciler{c: NewPodController(base.Controller{ManagementClient: management, ManagementNamespace: "agent-a"})}

	desired := existing.DeepCopy()
	desired.Labels[rlarkv1alpha1.PodLabelLocalPodName] = utils.ParentLabelValue("pod")
	desired.Labels[rlarkv1alpha1.PodLabelTaskName] = utils.ParentLabelValue("task")
	desired.Annotations = map[string]string{
		utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelLocalPodName): "pod",
		utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelTaskName):     "task",
	}
	desired.Status.Phase = rlarkv1alpha1.PodPhaseRunning

	if _, err := r.updateManagementPod(context.Background(), logr.Discard(), desired); err != nil {
		t.Fatalf("updating a Pod with verbatim name labels must not conflict: %v", err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(existing), &got); err != nil {
		t.Fatal(err)
	}
	if got.Labels[rlarkv1alpha1.PodLabelTaskName] != utils.ParentLabelValue("task") {
		t.Fatalf("Task name label was not migrated to the digest: %v", got.Labels)
	}
	if got.Annotations[utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelTaskName)] != "task" {
		t.Fatalf("Task name annotation was not backfilled: %v", got.Annotations)
	}
	if got.Status.Phase != rlarkv1alpha1.PodPhaseRunning {
		t.Fatalf("status was not pushed: %+v", got.Status)
	}
}

func TestUpdateManagementPodRejectsContradictoryPartialIdentity(t *testing.T) {
	scheme := testScheme(t)
	for _, tc := range []struct {
		name   string
		mutate func(*rlarkv1alpha1.Pod)
	}{
		{"local UID", func(p *rlarkv1alpha1.Pod) { p.Labels[rlarkv1alpha1.PodLabelLocalPodUID] = "other" }},
		{"local name", func(p *rlarkv1alpha1.Pod) { p.Spec.PodName = "other" }},
		{"Task name", func(p *rlarkv1alpha1.Pod) { p.Spec.TaskName = "other" }},
		{"Task namespace", func(p *rlarkv1alpha1.Pod) { p.Spec.TaskNamespace = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			existing := &rlarkv1alpha1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-uid", Namespace: "agent-a", Labels: map[string]string{}}}
			tc.mutate(existing)
			desired := &rlarkv1alpha1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-uid", Namespace: "agent-a", Labels: map[string]string{
				rlarkv1alpha1.PodLabelLocalPodUID:  "pod-uid",
				rlarkv1alpha1.PodLabelLocalPodName: utils.ParentLabelValue("pod"),
				rlarkv1alpha1.PodLabelTaskName:     utils.ParentLabelValue("task"),
			}}, Spec: rlarkv1alpha1.PodSpec{PodName: "pod", TaskName: "task", TaskNamespace: "agent-a"}}
			management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(existing).Build()
			r := &pushPodReconciler{c: NewPodController(base.Controller{ManagementClient: management})}
			if _, err := r.updateManagementPod(context.Background(), logr.Discard(), desired); !apierrors.IsConflict(err) {
				t.Fatalf("error = %v, want conflict", err)
			}
		})
	}
}

func TestUpdateManagementPodRejectsCompletelyUnannotatedSameName(t *testing.T) {
	scheme := testScheme(t)
	existing := &rlarkv1alpha1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-uid", Namespace: "agent-a"}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(existing).Build()
	r := &pushPodReconciler{c: NewPodController(base.Controller{ManagementClient: management})}
	desired := managementPod("pod-uid", "agent-a", "work", "pod", "pod-uid")
	desired.Labels[rlarkv1alpha1.PodLabelTaskName] = "task"
	desired.Labels[rlarkv1alpha1.PodLabelTaskUID] = "task-uid"
	desired.Spec.TaskName, desired.Spec.TaskNamespace = "task", "agent-a"

	if _, err := r.updateManagementPod(context.Background(), logr.Discard(), desired); !apierrors.IsConflict(err) {
		t.Fatalf("error = %v, want conflict", err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(existing), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Labels) != 0 || !reflect.DeepEqual(got.Spec, rlarkv1alpha1.PodSpec{}) || got.Status != (rlarkv1alpha1.PodStatus{}) {
		t.Fatalf("unannotated same-name Pod was modified: labels=%v spec=%+v status=%+v", got.Labels, got.Spec, got.Status)
	}
}

func TestUpdateManagementPodRejectsControllerOwnerMismatch(t *testing.T) {
	scheme := testScheme(t)
	controller := true
	existing := &rlarkv1alpha1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "pod-uid", Namespace: "agent-a",
		Labels:          map[string]string{rlarkv1alpha1.PodLabelDomain: "old", "other.io/label": "keep"},
		OwnerReferences: []metav1.OwnerReference{{Kind: "Task", Name: "old", UID: "old", Controller: &controller}},
	}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(existing).Build()
	r := &pushPodReconciler{c: NewPodController(base.Controller{ManagementClient: management})}
	desired := existing.DeepCopy()
	desired.Labels = map[string]string{rlarkv1alpha1.PodLabelAgentScope: "agent-a"}
	desired.OwnerReferences = nil
	if _, err := r.updateManagementPod(context.Background(), logr.Discard(), desired); !apierrors.IsConflict(err) {
		t.Fatalf("error = %v, want conflict", err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(existing), &got); err != nil {
		t.Fatal(err)
	}
	if got.Labels[rlarkv1alpha1.PodLabelDomain] != "old" || got.Labels["other.io/label"] != "keep" || len(got.OwnerReferences) != 1 {
		t.Fatalf("conflicting Pod was modified: labels=%v owners=%v", got.Labels, got.OwnerReferences)
	}
}

func TestDelayedDeleteDoesNotDeleteReplacementUID(t *testing.T) {
	scheme := testScheme(t)
	current := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "work", UID: "uid-b"}}
	old := managementPod("uid-a", "agent-a", "work", "pod", "uid-a")
	newPod := managementPod("uid-b", "agent-a", "work", "pod", "uid-b")
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(old, newPod).Build()
	local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(current).Build()
	r := &pushPodReconciler{c: NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: local, ManagementNamespace: "agent-a"})}

	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "pod", Namespace: "work"}}); err != nil {
		t.Fatal(err)
	}
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(newPod), &rlarkv1alpha1.Pod{}); err != nil {
		t.Fatalf("replacement management Pod deleted: %v", err)
	}
}

func TestUIDDeleteEventDeletesOnlyMatchingScopedPod(t *testing.T) {
	scheme := testScheme(t)
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "agent-a", UID: "task-uid"}}
	old := managementPod("uid-a", "agent-a", "work", "pod", "uid-a")
	replacement := managementPod("uid-b", "agent-a", "work", "pod", "uid-b")
	unrelated := managementPod("uid-c", "agent-a", "work", "other", "uid-c")
	localReplacement := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "work", UID: "uid-b", Annotations: map[string]string{
		"rlark.io/management-task-name": "task", "rlark.io/management-task-namespace": "agent-a", "rlark.io/management-task-uid": "task-uid",
	}}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(old, replacement, unrelated, task).Build()
	c := NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(localReplacement).Build(), ManagementNamespace: "agent-a"})
	c.deleteUIDs[types.NamespacedName{Name: "pod", Namespace: "work"}] = []types.UID{"uid-a"}
	r := &pushPodReconciler{c: c}
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "pod", Namespace: "work"}}); err != nil {
		t.Fatal(err)
	}
	assertNotFound(t, management, old)
	assertExists(t, management, replacement)
	assertExists(t, management, unrelated)
}

func TestDeleteQueueAcknowledgesOnlySuccessfulItems(t *testing.T) {
	scheme := testScheme(t)
	first := managementPod("uid-a", "agent-a", "work", "pod", "uid-a")
	failed := managementPod("uid-b", "agent-a", "work", "pod", "uid-b")
	rest := managementPod("uid-c", "agent-a", "work", "pod", "uid-c")
	baseClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(first, failed, rest).Build()
	management := &failingDeleteClient{Client: baseClient, failName: "uid-b"}
	c := NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: fake.NewClientBuilder().WithScheme(scheme).Build(), ManagementNamespace: "agent-a"})
	key := types.NamespacedName{Name: "pod", Namespace: "work"}
	c.deleteUIDs[key] = []types.UID{"uid-a", "uid-b", "uid-c"}
	if _, err := (&pushPodReconciler{c: c}).Reconcile(context.Background(), reconcile.Request{NamespacedName: key}); err == nil {
		t.Fatal("expected delete failure")
	}
	assertNotFound(t, baseClient, first)
	assertExists(t, baseClient, failed)
	assertExists(t, baseClient, rest)
	got := c.pendingDeleteUIDs(key)
	if len(got) != 2 || got[0] != "uid-b" || got[1] != "uid-c" {
		t.Fatalf("pending UIDs = %v, want [uid-b uid-c]", got)
	}
}

func TestOrphanSweepRecoveryScopeLegacyAndUIDRace(t *testing.T) {
	scheme := testScheme(t)
	localCurrent := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "reused", Namespace: "work", UID: "uid-b"}}
	orphan := managementPod("orphan", "agent-a", "work", "gone", "uid-orphan")
	stale := managementPod("uid-a", "agent-a", "work", "reused", "uid-a")
	current := managementPod("uid-b", "agent-a", "work", "reused", "uid-b")
	otherScope := managementPod("other", "agent-b", "work", "gone", "uid-other")
	legacy := managementPod("legacy", "", "work", "gone", "")
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(orphan, stale, current, otherScope, legacy).Build()
	local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(localCurrent).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: local, ManagementNamespace: "agent-a"}), time.Minute, 1)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sweeper.now = func() time.Time { return now }

	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertExists(t, management, orphan)
	assertExists(t, management, stale)
	now = now.Add(16 * time.Minute)
	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertNotFound(t, management, orphan)
	assertNotFound(t, management, stale)
	assertExists(t, management, current)
	assertExists(t, management, otherScope)
	assertExists(t, management, legacy)
}

func TestOrphanSweepAbortsOnLocalAPIError(t *testing.T) {
	scheme := testScheme(t)
	first := managementPod("first", "agent-a", "work", "first", "uid-first")
	second := managementPod("second", "agent-a", "work", "second", "uid-second")
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(first, second).Build()
	localErr := errors.New("local API unavailable")
	local := &failingGetClient{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), err: localErr}
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: local, ManagementNamespace: "agent-a"}), time.Minute, 1)

	if err := sweeper.Sweep(context.Background()); !errors.Is(err, localErr) {
		t.Fatalf("Sweep error = %v, want %v", err, localErr)
	}
	assertExists(t, management, first)
	assertExists(t, management, second)
}

func TestOrphanSweepContinuesAfterObjectError(t *testing.T) {
	scheme := testScheme(t)
	first := managementPod("first", "agent-a", "work", "first", "uid-first")
	second := managementPod("second", "agent-a", "work", "second", "uid-second")
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(first, second).Build()
	localErr := errors.New("later local API unavailable")
	localBase := fake.NewClientBuilder().WithScheme(scheme).Build()
	local := &failingNamedGetClient{Client: localBase, name: "second", err: localErr}
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: local, ManagementNamespace: "agent-a"}), time.Minute, 10)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sweeper.now = func() time.Time { return now }

	if err := sweeper.Sweep(context.Background()); !errors.Is(err, localErr) {
		t.Fatalf("Sweep error = %v, want %v", err, localErr)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(first), &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[staleSinceAnnotation] != now.Format(time.RFC3339Nano) || got.Status.Phase != rlarkv1alpha1.PodPhaseUnknown {
		t.Fatalf("failure for another Pod blocked cleanup: annotations=%v status=%+v", got.Annotations, got.Status)
	}
}

func TestOrphanSweepRechecksBeforeDeleting(t *testing.T) {
	scheme := testScheme(t)
	pod := managementPod("pod-uid", "agent-a", "work", "pod", "pod-uid")
	pod.Annotations = map[string]string{staleSinceAnnotation: time.Now().Add(-time.Hour).Format(time.RFC3339Nano)}
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build()
	local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "work", UID: "pod-uid"}}).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: local, ManagementNamespace: "agent-a"}), time.Minute, 10)
	sweeper.now = func() time.Time { return time.Now() }

	if err := sweeper.markOrDeleteStale(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	assertExists(t, management, pod)
}

func TestOrphanSweepDeletesMissingOrReplacedTask(t *testing.T) {
	scheme := testScheme(t)
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "work", UID: "pod-uid"}}
	missing := managementPod("missing", "agent-a", "work", "pod", "pod-uid")
	missing.Spec.TaskName, missing.Spec.TaskNamespace = "gone", "agent-a"
	missing.Labels[rlarkv1alpha1.PodLabelTaskName], missing.Labels[rlarkv1alpha1.PodLabelTaskUID] = "gone", "old-task"
	replaced := managementPod("replaced", "agent-a", "work", "pod", "pod-uid")
	replaced.Spec.TaskName, replaced.Spec.TaskNamespace = "task", "agent-a"
	replaced.Labels[rlarkv1alpha1.PodLabelTaskName], replaced.Labels[rlarkv1alpha1.PodLabelTaskUID] = "task", "old-task"
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "agent-a", UID: "new-task"}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(missing, replaced, task).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(local).Build(), ManagementNamespace: "agent-a"}), time.Minute, 10)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sweeper.now = func() time.Time { return now }
	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertExists(t, management, missing)
	assertExists(t, management, replaced)
	now = now.Add(16 * time.Minute)
	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertNotFound(t, management, missing)
	assertNotFound(t, management, replaced)
}

func TestOrphanSweepResetsMalformedStaleSince(t *testing.T) {
	scheme := testScheme(t)
	pod := managementPod("uid", "agent-a", "work", "gone", "uid")
	pod.Annotations = map[string]string{staleSinceAnnotation: "invalid"}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(pod).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: fake.NewClientBuilder().WithScheme(scheme).Build(), ManagementNamespace: "agent-a"}), time.Minute, 10)
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	sweeper.now = func() time.Time { return now }
	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(pod), &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[staleSinceAnnotation] != now.Format(time.RFC3339Nano) {
		t.Fatalf("stale-since = %q, want %q", got.Annotations[staleSinceAnnotation], now.Format(time.RFC3339Nano))
	}
}

func TestOrphanSweepRecoveryUpdatesStatusAndClearsStale(t *testing.T) {
	scheme := testScheme(t)
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "agent-a", UID: "task-uid"}}
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: apis.Namespace, UID: "pod-uid", Annotations: map[string]string{
		"rlark.io/management-task-name": "task", "rlark.io/management-task-namespace": "agent-a", "rlark.io/management-task-uid": "task-uid",
	}}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.2"}}
	pod := managementPod("pod-uid", "agent-a", apis.Namespace, "pod", "pod-uid")
	pod.Labels[rlarkv1alpha1.PodLabelTaskName] = "task"
	pod.Labels[rlarkv1alpha1.PodLabelTaskUID] = "task-uid"
	pod.Spec.TaskName, pod.Spec.TaskNamespace = "task", "agent-a"
	pod.Annotations = map[string]string{staleSinceAnnotation: time.Now().Add(-time.Minute).Format(time.RFC3339Nano)}
	pod.Status = rlarkv1alpha1.PodStatus{Phase: rlarkv1alpha1.PodPhaseUnknown, Message: "Stale: local Pod is missing or its identity changed"}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(pod, task).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(local, trustedStatefulSet(local, task)).Build(), ManagementNamespace: "agent-a"}), time.Minute, 10)
	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(pod), &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[staleSinceAnnotation] != "" || got.Status.Phase != rlarkv1alpha1.PodPhaseRunning || got.Status.Node != "node-a" || got.Status.IP != "10.0.0.2" || got.Status.Message != "" {
		t.Fatalf("recovered Pod = annotations=%v status=%+v", got.Annotations, got.Status)
	}
}

func TestOrphanSweepRecoversLegacyStatefulSetPodWithoutTaskUID(t *testing.T) {
	scheme := testScheme(t)
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "agent-a", UID: "task-uid"}}
	controller := true
	statefulSet := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: task.Name, Namespace: apis.Namespace, UID: "sts-uid", Annotations: map[string]string{
		"rlark.io/management-task-name": "task", "rlark.io/management-task-namespace": "agent-a", "rlark.io/management-task-uid": "task-uid",
	}}}
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: apis.Namespace, UID: "pod-uid", Annotations: map[string]string{
		"rlark.io/management-task-name": "task", "rlark.io/management-task-namespace": "agent-a",
	}, OwnerReferences: []metav1.OwnerReference{{APIVersion: appsv1.SchemeGroupVersion.String(), Kind: "StatefulSet", Name: statefulSet.Name, UID: statefulSet.UID, Controller: &controller}}},
		Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.2"}}
	pod := managementPod("pod-uid", "agent-a", apis.Namespace, "pod", "pod-uid")
	pod.Labels[rlarkv1alpha1.PodLabelTaskName] = "task"
	pod.Labels[rlarkv1alpha1.PodLabelTaskUID] = "task-uid"
	pod.Spec.TaskName, pod.Spec.TaskNamespace = "task", "agent-a"
	pod.Annotations = map[string]string{staleSinceAnnotation: time.Now().Add(-time.Minute).Format(time.RFC3339Nano)}
	pod.Status = rlarkv1alpha1.PodStatus{Phase: rlarkv1alpha1.PodPhaseUnknown, Message: "stale"}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(pod, task).Build()
	localClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(local, statefulSet).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: localClient, ManagementNamespace: "agent-a"}), time.Minute, 10)
	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(pod), &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[staleSinceAnnotation] != "" || got.Status.Phase != rlarkv1alpha1.PodPhaseRunning || got.Status.Node != "node-a" || got.Status.IP != "10.0.0.2" || got.Labels[rlarkv1alpha1.PodLabelTaskUID] != "task-uid" {
		t.Fatalf("legacy Pod was not recovered: labels=%v annotations=%v status=%+v", got.Labels, got.Annotations, got.Status)
	}
}

func TestOrphanSweepConservativelyBackfillsLegacyIdentity(t *testing.T) {
	scheme := testScheme(t)
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "agent-a", UID: "task-uid"}, Spec: rlarkv1alpha1.TaskSpec{Placement: rlarkv1alpha1.TaskPlacementSpec{}}}
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: apis.Namespace, UID: "pod-uid", Annotations: map[string]string{
		"rlark.io/management-task-name": "task", "rlark.io/management-task-namespace": "agent-a", "rlark.io/management-task-uid": "task-uid",
	}}}
	legacy := managementPod("pod-uid", "", apis.Namespace, "pod", "")
	legacy.Spec.TaskName, legacy.Spec.TaskNamespace, legacy.Spec.Domain = "task", "agent-a", "domain-a"
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(legacy, task).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(local, trustedStatefulSet(local, task)).Build(), ManagementNamespace: "agent-a"}), time.Minute, 10)
	sweeper.now = func() time.Time { return time.Now() }
	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(legacy), &got); err != nil {
		t.Fatal(err)
	}
	if got.Labels[rlarkv1alpha1.PodLabelAgentScope] != "agent-a" || got.Labels[rlarkv1alpha1.PodLabelTaskUID] != "task-uid" || got.Labels[rlarkv1alpha1.PodLabelLocalPodUID] != "pod-uid" {
		t.Fatalf("legacy identity not backfilled: %v", got.Labels)
	}
}

func TestOrphanSweepDeletesLegacyPodWithMissingLocalPod(t *testing.T) {
	scheme := testScheme(t)
	legacy := managementPod("pod-uid", "", "work", "pod", "")
	legacy.Spec.TaskName, legacy.Spec.TaskNamespace = "task", "agent-a"
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(legacy).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: fake.NewClientBuilder().WithScheme(scheme).Build(), ManagementNamespace: "agent-a"}), time.Minute, 10)
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	sweeper.now = func() time.Time { return now }

	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	var marked rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(legacy), &marked); err != nil {
		t.Fatal(err)
	}
	if marked.Annotations[staleSinceAnnotation] != now.Format(time.RFC3339Nano) || marked.Status.Phase != rlarkv1alpha1.PodPhaseUnknown {
		t.Fatalf("legacy Pod was not marked stale: annotations=%v status=%+v", marked.Annotations, marked.Status)
	}
	assertExists(t, management, legacy)

	now = now.Add(16 * time.Minute)
	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertNotFound(t, management, legacy)
}

func TestOrphanSweepLeavesAmbiguousLegacyPod(t *testing.T) {
	scheme := testScheme(t)
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "work", UID: "replacement-uid"}}
	legacy := managementPod("pod-uid", "", "work", "pod", "")
	legacy.Spec.TaskName, legacy.Spec.TaskNamespace = "task", "agent-a"
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(legacy).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{ManagementClient: management, LocalKubeClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(local).Build(), ManagementNamespace: "agent-a"}), time.Minute, 10)

	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(legacy), &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[staleSinceAnnotation] != "" {
		t.Fatalf("ambiguous legacy Pod was marked stale: %v", got.Annotations)
	}
}

// labelValidatingClient rejects writes whose labels the API server would
// reject. The fake client does not validate label values, so without this
// wrapper a regression that copies an over-long name into a label would pass.
type labelValidatingClient struct {
	client.Client
}

func (c *labelValidatingClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if err := validateLabels(obj); err != nil {
		return err
	}
	return c.Client.Create(ctx, obj, opts...)
}

func (c *labelValidatingClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if err := validateLabels(obj); err != nil {
		return err
	}
	return c.Client.Update(ctx, obj, opts...)
}

func (c *labelValidatingClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if err := validateLabels(obj); err != nil {
		return err
	}
	return c.Client.Patch(ctx, obj, patch, opts...)
}

func validateLabels(obj client.Object) error {
	for _, value := range obj.GetLabels() {
		if msgs := validation.IsValidLabelValue(value); len(msgs) > 0 {
			return apierrors.NewInvalid(
				rlarkv1alpha1.GroupVersion.WithKind("Pod").GroupKind(),
				obj.GetName(),
				field.ErrorList{field.Invalid(field.NewPath("metadata", "labels"), value, msgs[0])},
			)
		}
	}
	return nil
}

// longTaskName mirrors a real Task name (job name plus template name), which
// routinely exceeds the 63-byte label value limit.
func longTaskName() string {
	return strings.Repeat("job1job2job3job4job5", 4) + "-actor"
}

func TestManagementPodLabelsHoldLongNames(t *testing.T) {
	scheme := testScheme(t)
	taskName := longTaskName()
	localName := taskName + "-0"
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: taskName, Namespace: "agent-a", UID: "task-uid"}}
	management := &labelValidatingClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(task).Build()}
	r := &pushPodReconciler{c: NewPodController(base.Controller{ManagementClient: management, ManagementNamespace: "agent-a"})}
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: localName, Namespace: "work", UID: "pod-uid"}}

	got := r.buildRLarkPodFromK8sPod(local, task)
	for key, want := range map[string]string{
		rlarkv1alpha1.PodLabelTaskName:     utils.ParentLabelValue(taskName),
		rlarkv1alpha1.PodLabelLocalPodName: utils.ParentLabelValue(localName),
	} {
		if got.Labels[key] != want {
			t.Errorf("label %s = %q, want %q", key, got.Labels[key], want)
		}
	}
	if err := validateLabels(got); err != nil {
		t.Fatalf("built Pod carries invalid labels: %v", err)
	}
	if got.Spec.TaskName != taskName || got.Spec.PodName != localName {
		t.Errorf("exact names must stay in the spec: taskName=%q podName=%q", got.Spec.TaskName, got.Spec.PodName)
	}
	if err := management.Create(context.Background(), got); err != nil {
		t.Fatalf("management Pod was rejected: %v", err)
	}
}

func TestOrphanSweepBackfillsLabelsForLongNames(t *testing.T) {
	scheme := testScheme(t)
	taskName := longTaskName()
	localName := taskName + "-0"
	domainName := strings.Repeat("domain1domain2domain3", 4)
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: taskName, Namespace: "agent-a", UID: "task-uid"}}
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: localName, Namespace: apis.Namespace, UID: "pod-uid",
		Annotations: map[string]string{
			"rlark.io/management-task-name":      taskName,
			"rlark.io/management-task-namespace": "agent-a",
			"rlark.io/management-task-uid":       "task-uid",
		},
	}}
	legacy := &rlarkv1alpha1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-uid", Namespace: "agent-a"},
		Spec: rlarkv1alpha1.PodSpec{
			PodName: localName, PodNamespace: apis.Namespace,
			TaskName: taskName, TaskNamespace: "agent-a", Domain: domainName,
		},
	}
	management := &labelValidatingClient{Client: fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(task, legacy).Build()}
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{
		ManagementClient:    management,
		LocalKubeClient:     fake.NewClientBuilder().WithScheme(scheme).WithObjects(local, trustedStatefulSet(local, task)).Build(),
		ManagementNamespace: "agent-a",
	}), time.Minute, 10)

	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatalf("adopting a legacy Pod with long names failed: %v", err)
	}
	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(legacy), &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		rlarkv1alpha1.PodLabelTaskName:     utils.ParentLabelValue(taskName),
		rlarkv1alpha1.PodLabelLocalPodName: utils.ParentLabelValue(localName),
		rlarkv1alpha1.PodLabelDomain:       utils.ParentLabelValue(domainName),
	} {
		if got.Labels[key] != want {
			t.Errorf("label %s = %q, want %q", key, got.Labels[key], want)
		}
	}
	if err := validateLabels(&got); err != nil {
		t.Fatalf("adopted Pod carries invalid labels: %v", err)
	}
}

// longNamedTaskPod builds a management Pod in the canonical form the push path
// writes: the query label carries the digest while the spec keeps the exact
// Task name.
func longNamedTaskPod(taskName, taskUID string) *rlarkv1alpha1.Pod {
	pod := managementPod("pod-uid", "agent-a", "work", taskName+"-0", "pod-uid")
	pod.Labels[rlarkv1alpha1.PodLabelLocalPodName] = utils.ParentLabelValue(taskName + "-0")
	pod.Labels[rlarkv1alpha1.PodLabelTaskName] = utils.ParentLabelValue(taskName)
	pod.Labels[rlarkv1alpha1.PodLabelTaskUID] = taskUID
	pod.Spec.TaskName, pod.Spec.TaskNamespace = taskName, "agent-a"
	return pod
}

func newLongNameSweeper(t *testing.T, objects ...client.Object) (*OrphanSweeper, client.Client) {
	t.Helper()
	scheme := testScheme(t)
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: longTaskName() + "-0", Namespace: "work", UID: "pod-uid",
	}}
	management := &labelValidatingClient{Client: fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(objects...).Build()}
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{
		ManagementClient:    management,
		LocalKubeClient:     fake.NewClientBuilder().WithScheme(scheme).WithObjects(local).Build(),
		ManagementNamespace: "agent-a",
	}), time.Minute, 10)
	return sweeper, management
}

// TestOrphanSweepKeepsPodOfLiveLongNamedTask pins the identity check to the
// exact Task name in the spec. Resolving the Task from the digest label makes
// every long-named Task look deleted and retires healthy management Pods.
func TestOrphanSweepKeepsPodOfLiveLongNamedTask(t *testing.T) {
	taskName := longTaskName()
	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: taskName, Namespace: "agent-a", UID: "task-uid"}}
	pod := longNamedTaskPod(taskName, "task-uid")
	sweeper, management := newLongNameSweeper(t, task, pod)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sweeper.now = func() time.Time { return now }

	for range 3 {
		if err := sweeper.Sweep(context.Background()); err != nil {
			t.Fatalf("sweeping a live long-named Task failed: %v", err)
		}
		now = now.Add(16 * time.Minute)
	}

	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(pod), &got); err != nil {
		t.Fatalf("management Pod of a live Task must survive the sweep: %v", err)
	}
	if value := got.Annotations[staleSinceAnnotation]; value != "" {
		t.Errorf("management Pod of a live Task was marked stale at %q", value)
	}
	if got.Status.Phase == rlarkv1alpha1.PodPhaseUnknown {
		t.Errorf("management Pod of a live Task was reported as %q: %s", got.Status.Phase, got.Status.Message)
	}
}

// TestOrphanSweepRetiresLongNamedTaskThatIsReallyGone guards the opposite
// direction, so resolving the Task by its exact name does not keep genuinely
// orphaned management Pods alive.
func TestOrphanSweepRetiresLongNamedTaskThatIsReallyGone(t *testing.T) {
	taskName := longTaskName()
	for name, task := range map[string]*rlarkv1alpha1.Task{
		"deleted":     nil,
		"replacedUID": {ObjectMeta: metav1.ObjectMeta{Name: taskName, Namespace: "agent-a", UID: "new-task-uid"}},
	} {
		t.Run(name, func(t *testing.T) {
			pod := longNamedTaskPod(taskName, "task-uid")
			objects := []client.Object{pod}
			if task != nil {
				objects = append(objects, task)
			}
			sweeper, management := newLongNameSweeper(t, objects...)
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			sweeper.now = func() time.Time { return now }

			if err := sweeper.Sweep(context.Background()); err != nil {
				t.Fatal(err)
			}
			assertExists(t, management, pod)
			now = now.Add(16 * time.Minute)
			if err := sweeper.Sweep(context.Background()); err != nil {
				t.Fatal(err)
			}
			assertNotFound(t, management, pod)
		})
	}
}

func managementPod(name, scope, namespace, localName, uid string) *rlarkv1alpha1.Pod {
	labels := map[string]string{
		rlarkv1alpha1.PodLabelLocalPodName: localName, rlarkv1alpha1.PodLabelLocalPodNamespace: namespace,
	}
	if scope != "" {
		labels[rlarkv1alpha1.PodLabelAgentScope] = scope
	}
	if uid != "" {
		labels[rlarkv1alpha1.PodLabelLocalPodUID] = uid
	}
	return &rlarkv1alpha1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "agent-a", Labels: labels}, Spec: rlarkv1alpha1.PodSpec{PodName: localName, PodNamespace: namespace}}
}

func assertExists(t *testing.T, c client.Client, pod *rlarkv1alpha1.Pod) {
	t.Helper()
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(pod), &rlarkv1alpha1.Pod{}); err != nil {
		t.Fatalf("expected %s to exist: %v", pod.Name, err)
	}
}

func assertNotFound(t *testing.T, c client.Client, pod *rlarkv1alpha1.Pod) {
	t.Helper()
	err := c.Get(context.Background(), client.ObjectKeyFromObject(pod), &rlarkv1alpha1.Pod{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected %s to be deleted, got %v", pod.Name, err)
	}
}

func (c *countingClient) Status() client.StatusWriter {
	return &countingStatusWriter{SubResourceWriter: c.Client.Status(), parent: c}
}

type countingStatusWriter struct {
	client.SubResourceWriter
	parent *countingClient
}

func (w *countingStatusWriter) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
	w.parent.statusPatches++
	return w.SubResourceWriter.Patch(ctx, obj, patch, opts...)
}

func TestUpdateManagementPodSkipsUnchangedWrites(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	pod := &rlarkv1alpha1.Pod{}
	pod.Name = "uid"
	pod.Namespace = "cluster"
	pod.Labels = map[string]string{"task": "task", rlarkv1alpha1.PodLabelAgentScope: "cluster"}
	pod.Spec.TaskName = "task"
	pod.Status.Phase = rlarkv1alpha1.PodPhaseRunning

	wrapped := &countingClient{Client: fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&rlarkv1alpha1.Pod{}).
		WithObjects(pod).
		Build()}
	r := &pushPodReconciler{c: NewPodController(base.Controller{ManagementClient: wrapped})}
	desiredUnchanged := pod.DeepCopy()

	if _, err := r.updateManagementPod(context.Background(), logr.Discard(), desiredUnchanged); err != nil {
		t.Fatal(err)
	}
	if wrapped.patches != 0 || wrapped.statusPatches != 0 {
		t.Fatalf("unchanged Pod caused patches: spec=%d status=%d", wrapped.patches, wrapped.statusPatches)
	}

	desired := pod.DeepCopy()
	desired.Status.IP = "10.0.0.1"
	if _, err := r.updateManagementPod(context.Background(), logr.Discard(), desired); err != nil {
		t.Fatal(err)
	}
	if wrapped.patches != 0 || wrapped.statusPatches != 1 {
		t.Fatalf("status-only change caused patches: spec=%d status=%d, want 0/1", wrapped.patches, wrapped.statusPatches)
	}
}

// TestOrphanSweepMigratesNamesAlongsideDigestLabels covers the Pod an upgrade
// leaves behind when the sweeper, rather than the push reconciler, is the next
// component to observe it. The sweeper writes the identity labels, which are
// digests for names too long to be label values, so the names themselves only
// survive in the annotations. Replacing the whole annotation map with the stale
// marker dropped them, leaving a Pod whose Task and local Pod names no reader
// could resolve, because a digest cannot be reversed.
func TestOrphanSweepMigratesNamesAlongsideDigestLabels(t *testing.T) {
	scheme := testScheme(t)
	taskName := testutil.LongName(t, "ta-d41977980d9b4ff5")
	localPodName := testutil.LongName(t, "po-d41977980d9b4ff5")

	task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: taskName, Namespace: "agent-a", UID: "task-uid"}}
	local := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: localPodName, Namespace: apis.Namespace, UID: "pod-uid",
		Annotations: map[string]string{
			"rlark.io/management-task-name":      taskName,
			"rlark.io/management-task-namespace": "agent-a",
			"rlark.io/management-task-uid":       "task-uid",
		},
	}, Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.2"}}

	// The Pod an earlier agent stored: the identity labels are present, but
	// nothing carries the names, so only the annotations can repair it.
	pod := managementPod("pod-uid", "agent-a", apis.Namespace, localPodName, "pod-uid")
	pod.Labels[rlarkv1alpha1.PodLabelLocalPodName] = utils.ParentLabelValue(localPodName)
	pod.Labels[rlarkv1alpha1.PodLabelTaskName] = utils.ParentLabelValue(taskName)
	pod.Labels[rlarkv1alpha1.PodLabelTaskUID] = "task-uid"
	pod.Spec.TaskName, pod.Spec.TaskNamespace = taskName, "agent-a"
	pod.Annotations = nil

	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(pod, task).Build()
	sweeper := NewOrphanSweeper(NewPodController(base.Controller{
		ManagementClient:    management,
		LocalKubeClient:     fake.NewClientBuilder().WithScheme(scheme).WithObjects(local, trustedStatefulSet(local, task)).Build(),
		ManagementNamespace: "agent-a",
	}), time.Minute, 10)
	if err := sweeper.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	var got rlarkv1alpha1.Pod
	if err := management.Get(context.Background(), client.ObjectKeyFromObject(pod), &got); err != nil {
		t.Fatal(err)
	}
	testutil.RequireValidLabels(t, &got)
	// The digest labels keep identity, and the annotations have to come with
	// them, otherwise the sweep migration loses the names for good.
	if want := utils.ParentLabelValue(taskName); got.Labels[rlarkv1alpha1.PodLabelTaskName] != want {
		t.Fatalf("swept Pod %s label = %q, want the digest %q",
			rlarkv1alpha1.PodLabelTaskName, got.Labels[rlarkv1alpha1.PodLabelTaskName], want)
	}
	if key := utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelTaskName); got.Annotations[key] != taskName {
		t.Fatalf("swept Pod %s = %q, want the Task name %q", key, got.Annotations[key], taskName)
	}
	if key := utils.ParentNameAnnotation(rlarkv1alpha1.PodLabelLocalPodName); got.Annotations[key] != localPodName {
		t.Fatalf("swept Pod %s = %q, want the local Pod name %q", key, got.Annotations[key], localPodName)
	}
	// Recovery still has to clear the stale marker it would otherwise leave.
	if got.Annotations[staleSinceAnnotation] != "" {
		t.Fatalf("swept Pod kept a stale marker: %q", got.Annotations[staleSinceAnnotation])
	}
}

// trustedStatefulSet attaches the Pod to the UID-bound Task root observed during a sweep.
func trustedStatefulSet(p *corev1.Pod, task *rlarkv1alpha1.Task) *appsv1.StatefulSet {
	root := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: task.Name, Namespace: p.Namespace, UID: "workload-uid", Annotations: kubernetesobjects.WorkloadAnnotations(task)}}
	p.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(root, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}
	return root
}
