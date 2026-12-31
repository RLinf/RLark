package addon

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
)

func TestAddonReadiness(t *testing.T) {
	tests := []struct {
		phase      rlarkv1alpha1.AddonPhase
		wantStatus metav1.ConditionStatus
		wantReason string
	}{
		{rlarkv1alpha1.AddonPhaseReady, metav1.ConditionTrue, addonReasonReady},
		{rlarkv1alpha1.AddonPhaseFailed, metav1.ConditionFalse, addonReasonFailed},
		{rlarkv1alpha1.AddonPhaseInstalling, metav1.ConditionFalse, addonReasonInstalling},
		{rlarkv1alpha1.AddonPhaseUpgrading, metav1.ConditionFalse, addonReasonUpgrading},
		{rlarkv1alpha1.AddonPhasePending, metav1.ConditionUnknown, addonReasonUnknown},
		{rlarkv1alpha1.AddonPhase("Bogus"), metav1.ConditionUnknown, addonReasonUnknown},
	}

	for _, tt := range tests {
		t.Run(string(tt.phase), func(t *testing.T) {
			status, reason := addonReadiness(tt.phase)
			if status != tt.wantStatus || reason != tt.wantReason {
				t.Fatalf("addonReadiness(%q) = %s/%s, want %s/%s", tt.phase, status, reason, tt.wantStatus, tt.wantReason)
			}
		})
	}
}

func newAddonTestReconciler(t *testing.T, addon *rlarkv1alpha1.Addon) *pullReconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add scheme: %v", err)
	}
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(addon).
		WithStatusSubresource(&rlarkv1alpha1.Addon{}).
		Build()
	return &pullReconciler{c: &Controller{Controller: base.Controller{ManagementClient: cl}}}
}

func TestUpdateStatusAdvancesObservedGenerationAndWritesReady(t *testing.T) {
	addon := &rlarkv1alpha1.Addon{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Generation: 2},
		Spec:       rlarkv1alpha1.AddonSpec{Version: "v1"},
		Status: rlarkv1alpha1.AddonStatus{
			Phase:   rlarkv1alpha1.AddonPhaseReady,
			Message: "ready",
			Version: "v1",
			// Phase, message and version already converged, but the generation moved
			// on: ObservedGeneration must still advance or consumers would treat the
			// status as stale forever.
			ObservedGeneration: 1,
		},
	}
	r := newAddonTestReconciler(t, addon)

	r.updateStatus(context.Background(), addon, rlarkv1alpha1.AddonPhaseReady, "ready")

	var got rlarkv1alpha1.Addon
	if err := r.c.ManagementClient.Get(context.Background(), types.NamespacedName{Name: "a"}, &got); err != nil {
		t.Fatalf("failed to get addon: %v", err)
	}
	if got.Status.ObservedGeneration != 2 {
		t.Fatalf("observedGeneration = %d, want 2", got.Status.ObservedGeneration)
	}
	cond := findAddonCondition(got.Status.Conditions, rlarkv1alpha1.ConditionTypeReady)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != addonReasonReady {
		t.Fatalf("unexpected Ready condition: %#v", got.Status.Conditions)
	}
}

func TestUpdateStatusRecordsFailure(t *testing.T) {
	addon := &rlarkv1alpha1.Addon{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Generation: 1},
		Spec:       rlarkv1alpha1.AddonSpec{Version: "v1"},
	}
	r := newAddonTestReconciler(t, addon)

	r.updateStatus(context.Background(), addon, rlarkv1alpha1.AddonPhaseFailed, "render error")

	var got rlarkv1alpha1.Addon
	if err := r.c.ManagementClient.Get(context.Background(), types.NamespacedName{Name: "a"}, &got); err != nil {
		t.Fatalf("failed to get addon: %v", err)
	}
	if got.Status.Phase != rlarkv1alpha1.AddonPhaseFailed || got.Status.Message != "render error" {
		t.Fatalf("unexpected status: %#v", got.Status)
	}
	// A failed install must not publish the desired version as the observed one.
	if got.Status.Version != "" {
		t.Fatalf("failed addon reported version %q", got.Status.Version)
	}
	cond := findAddonCondition(got.Status.Conditions, rlarkv1alpha1.ConditionTypeReady)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != addonReasonFailed {
		t.Fatalf("unexpected Ready condition: %#v", got.Status.Conditions)
	}
	if cond.Message != "render error" {
		t.Fatalf("Ready condition message = %q, want %q", cond.Message, "render error")
	}
}

func findAddonCondition(conditions []metav1.Condition, conditionType string) *metav1.Condition {
	for i := range conditions {
		if conditions[i].Type == conditionType {
			return &conditions[i]
		}
	}
	return nil
}

func TestCheckReadyWaitsForRollout(t *testing.T) {
	labels := map[string]string{"rlark.io/addon-name": "a"}
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "d", Generation: 2, Labels: labels}, Spec: appsv1.DeploymentSpec{Replicas: ptr.To(int32(2))}, Status: appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 2, AvailableReplicas: 2}}
	ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "ds", Generation: 2, Labels: labels}, Status: appsv1.DaemonSetStatus{ObservedGeneration: 2, DesiredNumberScheduled: 2, UpdatedNumberScheduled: 2, NumberReady: 2, NumberAvailable: 2}}
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "ss", Generation: 2, Labels: labels}, Spec: appsv1.StatefulSetSpec{Replicas: ptr.To(int32(2))}, Status: appsv1.StatefulSetStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 2, AvailableReplicas: 2, CurrentRevision: "v2", UpdateRevision: "v2"}}
	for _, tc := range []struct {
		name    string
		object  client.Object
		mutate  func(client.Object)
		waiting string
	}{
		{"deployment-ready", d, nil, ""},
		{"deployment-generation", d, func(o client.Object) { o.(*appsv1.Deployment).Status.ObservedGeneration = 1 }, "generation"},
		{"deployment-updated", d, func(o client.Object) { o.(*appsv1.Deployment).Status.UpdatedReplicas = 0 }, "rollout"},
		{"deployment-old-replicas", d, func(o client.Object) { o.(*appsv1.Deployment).Status.Replicas = 3 }, "rollout"},
		{"deployment-not-ready", d, func(o client.Object) { o.(*appsv1.Deployment).Status.ReadyReplicas = 1 }, "ready"},
		{"deployment-available", d, func(o client.Object) { o.(*appsv1.Deployment).Status.AvailableReplicas = 1 }, ""},
		{"deployment-default-replicas", d, func(o client.Object) {
			o.(*appsv1.Deployment).Spec.Replicas = nil
			o.(*appsv1.Deployment).Status.Replicas = 1
			o.(*appsv1.Deployment).Status.UpdatedReplicas = 1
			o.(*appsv1.Deployment).Status.ReadyReplicas = 1
		}, ""},
		{"deployment-zero", d, func(o client.Object) {
			v := o.(*appsv1.Deployment)
			v.Spec.Replicas = ptr.To(int32(0))
			v.Status = appsv1.DeploymentStatus{ObservedGeneration: 2}
		}, ""},
		{"daemonset-ready", ds, nil, ""},
		{"daemonset-generation", ds, func(o client.Object) { o.(*appsv1.DaemonSet).Status.ObservedGeneration = 1 }, "generation"},
		{"daemonset-updated", ds, func(o client.Object) { o.(*appsv1.DaemonSet).Status.UpdatedNumberScheduled = 0 }, "updated"},
		{"daemonset-not-ready", ds, func(o client.Object) { o.(*appsv1.DaemonSet).Status.NumberReady = 1 }, "ready"},
		{"daemonset-available", ds, func(o client.Object) { o.(*appsv1.DaemonSet).Status.NumberAvailable = 1 }, ""},
		{"daemonset-zero", ds, func(o client.Object) { o.(*appsv1.DaemonSet).Status.DesiredNumberScheduled = 0 }, "no nodes"},
		{"daemonset-ondelete-wait", ds, func(o client.Object) {
			v := o.(*appsv1.DaemonSet)
			v.Spec.UpdateStrategy.Type = appsv1.OnDeleteDaemonSetStrategyType
			v.Status.UpdatedNumberScheduled = 1
		}, "updated"},
		{"daemonset-ondelete-ready", ds, func(o client.Object) {
			o.(*appsv1.DaemonSet).Spec.UpdateStrategy.Type = appsv1.OnDeleteDaemonSetStrategyType
		}, ""},
		{"statefulset-ready", ss, nil, ""},
		{"statefulset-generation", ss, func(o client.Object) { o.(*appsv1.StatefulSet).Status.ObservedGeneration = 1 }, "generation"},
		{"statefulset-updated", ss, func(o client.Object) { o.(*appsv1.StatefulSet).Status.UpdatedReplicas = 0 }, "rollout"},
		{"statefulset-not-ready", ss, func(o client.Object) { o.(*appsv1.StatefulSet).Status.ReadyReplicas = 1 }, "ready"},
		{"statefulset-old-replicas", ss, func(o client.Object) { o.(*appsv1.StatefulSet).Status.Replicas = 3 }, "rollout"},
		{"statefulset-available", ss, func(o client.Object) { o.(*appsv1.StatefulSet).Status.AvailableReplicas = 1 }, ""},
		{"statefulset-revision", ss, func(o client.Object) { o.(*appsv1.StatefulSet).Status.CurrentRevision = "v1" }, "revision"},
		{"statefulset-partition-keeps-old-replicas", ss, func(o client.Object) {
			v := o.(*appsv1.StatefulSet)
			v.Spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateStatefulSetStrategy{Partition: ptr.To(int32(1))}
			v.Status.UpdatedReplicas = 1
			v.Status.CurrentRevision = "v1"
		}, "rollout"},
		{"statefulset-ondelete-wait", ss, func(o client.Object) {
			v := o.(*appsv1.StatefulSet)
			v.Spec.UpdateStrategy.Type = appsv1.OnDeleteStatefulSetStrategyType
			v.Status.UpdatedReplicas = 1
		}, "rollout"},
		{"statefulset-ondelete-ready", ss, func(o client.Object) {
			v := o.(*appsv1.StatefulSet)
			v.Spec.UpdateStrategy.Type = appsv1.OnDeleteStatefulSetStrategyType
		}, ""},
		{"statefulset-zero", ss, func(o client.Object) {
			v := o.(*appsv1.StatefulSet)
			v.Spec.Replicas = ptr.To(int32(0))
			v.Status = appsv1.StatefulSetStatus{ObservedGeneration: 2, CurrentRevision: "v1", UpdateRevision: "v2"}
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			object := tc.object.DeepCopyObject().(client.Object)
			if tc.mutate != nil {
				tc.mutate(object)
			}
			scheme := runtime.NewScheme()
			if err := appsv1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(object).Build()
			r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
			ready, msg, err := r.checkReady(context.Background(), &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a"}})
			if err != nil || ready != (tc.waiting == "") || (tc.waiting != "" && !strings.Contains(msg, tc.waiting)) {
				t.Fatalf("ready=%v message=%s err=%v", ready, msg, err)
			}
		})
	}
}
