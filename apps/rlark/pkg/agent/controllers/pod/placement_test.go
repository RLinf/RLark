package pod

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func TestPushAndRecoveryRequireTheCurrentTenantWorkload(t *testing.T) {
	const id = "te-0000000000000001"
	const namespace = "ns-" + id
	for _, tc := range []struct {
		name, namespace, ownerRecord, rootTaskUID, podTaskUID, replicaSetUID, taskScope string
		wantReport, wantError                                                           bool
	}{
		{"current placement", namespace, "record", "task-uid", "task-uid", "rs", "agent-a", true, false},
		{"pod predating task UID annotation", apis.Namespace, "record", "task-uid", "", "rs", "agent-a", true, false},
		{"other tenant namespace", "ns-te-0000000000000002", "record", "task-uid", "task-uid", "rs", "agent-a", false, false},
		{"owner record mismatch", namespace, "different-record", "task-uid", "task-uid", "rs", "agent-a", false, true},
		{"replaced replica set", namespace, "record", "task-uid", "task-uid", "replacement", "agent-a", false, false},
		{"replaced root task", namespace, "record", "former-uid", "task-uid", "rs", "agent-a", false, false},
		{"stale pod task", namespace, "record", "task-uid", "former-uid", "rs", "agent-a", false, false},
		{"other registration", namespace, "record", "task-uid", "task-uid", "rs", "agent-b", false, false},
		{"ambiguous historical root", apis.Namespace, "record", "", "", "rs", "agent-a", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := testScheme(t)
			task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: tc.taskScope, UID: "task-uid", Labels: map[string]string{tenant.IDLabel: id}}}
			root := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: task.Name, Namespace: tc.namespace, UID: "root", Annotations: kubernetesobjects.WorkloadAnnotations(task)}}
			root.Annotations[kubernetesobjects.ManagementTaskUIDAnnotation] = tc.rootTaskUID
			rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "replicas", Namespace: tc.namespace, UID: "rs", OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(root, appsv1.SchemeGroupVersion.WithKind("Deployment"))}}}
			p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: tc.namespace, UID: "pod", Annotations: kubernetesobjects.WorkloadAnnotations(task), OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(rs, appsv1.SchemeGroupVersion.WithKind("ReplicaSet"))}}}
			p.Annotations[kubernetesobjects.ManagementTaskUIDAnnotation] = tc.podTaskUID
			rs.UID = types.UID(tc.replicaSetUID)
			record := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: apis.Namespace, Name: "tenant-placement-" + id, UID: "record"}, Immutable: ptr.To(true), Data: map[string]string{"tenantID": id, "namespace": namespace}}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace, Labels: map[string]string{tenant.IDLabel: id}, Annotations: map[string]string{"rlark.io/tenant-namespace-owner-uid": tc.ownerRecord}}}
			mgmt := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(task).Build()
			c := NewPodController(base.Controller{ManagementNamespace: "agent-a", ManagementClient: mgmt, LocalKubeClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(p, rs, root, ns, record).Build()})
			r := &pushPodReconciler{c: c}
			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(p)})
			if (err != nil) != tc.wantError {
				t.Fatalf("reconcile error = %v", err)
			}
			var report rlarkv1alpha1.Pod
			err = mgmt.Get(ctx, client.ObjectKey{Namespace: "agent-a", Name: "pod"}, &report)
			if tc.wantReport {
				if err != nil || report.Spec.PodNamespace != tc.namespace || tenant.IDOf(&report) != id {
					t.Fatalf("unexpected report or error: %+v, %v", report.Spec, err)
				}
			} else if !apierrors.IsNotFound(err) {
				t.Fatalf("unexpected report or error: %+v, %v", report.Spec, err)
			}
			sweeper := OrphanSweeper{c: c}
			refresh, err := sweeper.observeLocalPod(ctx, p)
			if (err != nil) != tc.wantError || (refresh != nil) != tc.wantReport {
				t.Fatalf("unexpected sweep decision: refresh=%t err=%v", refresh != nil, err)
			}
		})
	}
}
