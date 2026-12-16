package kubernetes

import (
	"encoding/json"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/evidence"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
)

func TestObjectComparatorUsesServiceCompatibilityProjection(t *testing.T) {
	current := agentruntime.TypedManifest{Object: []byte(`{"metadata":{"labels":{"owned":"value","external":"kept"}},"spec":{"clusterIP":"10.0.0.1","clusterIPs":["10.0.0.1"],"ports":[{"port":80,"protocol":"TCP","targetPort":80}],"selector":{"app":"task"},"type":"ClusterIP"}}`)}
	desiredManifest := agentruntime.TypedManifest{Object: []byte(`{"metadata":{"labels":{"owned":"value"}},"spec":{"ports":[{"port":80}],"selector":{"app":"task"}}}`)}
	equal, err := (ObjectComparator{}).Equal(current, agentruntime.DesiredObject{Manifest: desiredManifest, ReconcileProfile: kubernetesobjects.ServiceReconcileProfile}, agentruntime.ExecutionRevision{})
	if err != nil {
		t.Fatal(err)
	}
	if !equal {
		t.Fatal("API-server materialized Service fields caused false drift")
	}
}

func TestObjectComparatorDefaultsToJSONSemanticEquality(t *testing.T) {
	equal, err := (ObjectComparator{}).Equal(agentruntime.TypedManifest{Object: []byte(`{"a":1,"b":2}`)}, agentruntime.DesiredObject{Manifest: agentruntime.TypedManifest{Object: []byte(`{"b":2,"a":1}`)}}, agentruntime.ExecutionRevision{})
	if err != nil || !equal {
		t.Fatalf("equal=%v error=%v", equal, err)
	}
}

func TestObjectComparatorUsesBatchJobExecutionRevision(t *testing.T) {
	revision := validExecutionRevision()
	job := &batchv1.Job{}
	if err := WriteExecutionRevision(job, revision); err != nil {
		t.Fatal(err)
	}
	kind := agentruntime.ObjectKind{Group: "batch", Version: "v1", Kind: "Job"}
	desired := agentruntime.DesiredObject{Kind: kind, Manifest: agentruntime.TypedManifest{Type: kind, Object: []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"main","image":"example:v1"}]}}}}`)}, ReconcileProfile: kubernetesobjects.WorkloadReconcileProfile, UpdateMode: agentruntime.UpdateDeleteAndCreate}
	for _, tt := range []struct {
		name   string
		mutate func(*batchv1.Job, *agentruntime.ExecutionRevision)
		want   bool
	}{
		{"same revision", func(*batchv1.Job, *agentruntime.ExecutionRevision) {}, true},
		{"server fields", func(j *batchv1.Job, _ *agentruntime.ExecutionRevision) {
			j.UID, j.ResourceVersion = "job-uid", "12"
			j.Status.Active = 1
			j.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{batchv1.ControllerUidLabel: "job-uid"}}
			j.Spec.Template.Labels = map[string]string{batchv1.JobNameLabel: "generated"}
			j.Spec.Template.Spec.DNSPolicy = corev1.DNSClusterFirst
		}, true},
		{"direct Job drift", func(j *batchv1.Job, _ *agentruntime.ExecutionRevision) {
			j.Spec.Template.Spec.Containers = []corev1.Container{{Name: "main", Image: "direct-edit:v2"}}
		}, true},
		{"changed executable", func(_ *batchv1.Job, r *agentruntime.ExecutionRevision) {
			r.ExecutableDigest = string(evidence.NewDigest([]byte("changed")))
		}, false},
		{"changed binding", func(_ *batchv1.Job, r *agentruntime.ExecutionRevision) {
			r.BindingRevision = string(evidence.NewDigest([]byte("changed binding")))
		}, false},
		{"missing revision", func(j *batchv1.Job, _ *agentruntime.ExecutionRevision) { j.Annotations = nil }, false},
		{"invalid revision", func(j *batchv1.Job, _ *agentruntime.ExecutionRevision) {
			j.Annotations[ExecutableDigestAnnotation] = "invalid"
		}, false},
		{"deleting", func(j *batchv1.Job, _ *agentruntime.ExecutionRevision) {
			j.DeletionTimestamp = &metav1.Time{Time: time.Unix(1, 0)}
		}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current, expected := job.DeepCopy(), revision
			tt.mutate(current, &expected)
			data, err := json.Marshal(current)
			if err != nil {
				t.Fatal(err)
			}
			got, err := (ObjectComparator{}).Equal(agentruntime.TypedManifest{Type: kind, Object: data}, desired, expected)
			if err != nil || got != tt.want {
				t.Fatalf("equal=%v want=%v err=%v", got, tt.want, err)
			}
		})
	}
	if _, err := (ObjectComparator{}).Equal(agentruntime.TypedManifest{Type: kind, Object: []byte(`{"spec":`)}, desired, revision); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}

func TestObjectComparatorDeleteAndCreateDoesNotRequireJobKind(t *testing.T) {
	revision := validExecutionRevision()
	object := &metav1.PartialObjectMetadata{}
	if err := WriteExecutionRevision(object, revision); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Deployment", "StatefulSet"} {
		t.Run(name, func(t *testing.T) {
			kind := agentruntime.ObjectKind{Group: "apps", Version: "v1", Kind: name}
			desired := agentruntime.DesiredObject{Kind: kind, Manifest: agentruntime.TypedManifest{Type: kind, Object: []byte(`{"spec":{"different":true}}`)}, ReconcileProfile: kubernetesobjects.WorkloadReconcileProfile, UpdateMode: agentruntime.UpdateDeleteAndCreate}
			equal, err := (ObjectComparator{}).Equal(agentruntime.TypedManifest{Type: kind, Object: data}, desired, revision)
			if err != nil || !equal {
				t.Fatalf("equal=%v err=%v", equal, err)
			}
			desired.UpdateMode = agentruntime.UpdateApplyInPlace
			equal, err = (ObjectComparator{}).Equal(agentruntime.TypedManifest{Type: kind, Object: data}, desired, revision)
			if err != nil || equal {
				t.Fatalf("in-place comparison changed: equal=%v err=%v", equal, err)
			}
		})
	}
}
