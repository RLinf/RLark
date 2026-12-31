package archive

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubetesting "k8s.io/client-go/testing"
)

func TestRestoreKeepsOriginalJobCreationTime(t *testing.T) {
	const original = "2026-12-01T08:00:00Z"
	source := &Snapshot{Tenant: "a", Object: json.RawMessage(`{"metadata":{"creationTimestamp":"2026-12-01T08:00:00Z"},"spec":{"tasks":[{"name":"worker"}]}}`)}
	for i := 0; i < 2; i++ {
		job, err := buildJob(source, "saved", nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := job.Annotations[api.JobOriginalCreatedAtAnnotation]; got != original || !job.CreationTimestamp.IsZero() {
			t.Fatalf("restore %d: original=%q, instance creationTimestamp=%v", i+1, got, job.CreationTimestamp)
		}
		// Simulate the new instance's server-assigned time in the next snapshot.
		if err := job.CreationTimestamp.UnmarshalQueryParameter("2026-12-24T08:00:00Z"); err != nil {
			t.Fatal(err)
		}
		source.Object, err = json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRestoreClientValidatesCurrentPlacementBeforeCreate(t *testing.T) {
	for _, reason := range []string{"eligible", "nomatch", "tenant", "nocluster", "ambiguous", "offline", "cordoned", "draining", "delisted", "unschedulable", "unsupported", "native", "cluster-outage", "node-outage"} {
		t.Run(reason, func(t *testing.T) {
			ctx := context.Background()
			cluster := &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster", Labels: map[string]string{tenant.IDLabel: "a"}}, Spec: api.ClusterSpec{AgentNamespace: "agent"}, Status: api.ClusterStatus{Phase: api.ClusterOnline}}
			node := &api.Node{ObjectMeta: metav1.ObjectMeta{Name: "gpu", Namespace: "agent", Labels: map[string]string{tenant.IDLabel: "a"}}, Status: api.NodeStatus{
				ObservedNodeLabels: map[string]string{"accelerator": "A100"},
				Conditions:         []metav1.Condition{{Type: api.ConditionTypeSchedulable, Status: metav1.ConditionTrue}},
				CapabilitySnapshot: api.NodeCapabilitySnapshot{Runtime: api.NodeRuntimeCapability{Type: api.AgentTypeKubernetes, WorkloadKinds: []string{"rlinf.io/ray"}}},
			}}
			job := &api.Job{ObjectMeta: metav1.ObjectMeta{Name: "restored", Labels: map[string]string{tenant.IDLabel: "a"}}, Spec: api.JobSpec{Tasks: []api.JobTaskTemplate{{Name: "worker", TaskSpec: api.TaskSpec{
				Runtime: api.TaskRuntimeSpec{Kind: api.RuntimeKindKubernetes}, Workload: api.TaskWorkloadSpec{Kind: "rlinf.io/ray"}, Placement: api.TaskPlacementSpec{NodeSelector: map[string]string{"accelerator": "A100"}},
			}}}}}
			switch reason {
			case "nomatch":
				node.Status.ObservedNodeLabels["accelerator"] = "other"
			case "tenant":
				node.Labels[tenant.IDLabel] = "b"
			case "nocluster":
				cluster.Spec.AgentNamespace = "other"
			case "offline":
				cluster.Status.Phase = api.ClusterOffline
			case "cordoned":
				cluster.Spec.Cordoned = true
			case "draining":
				cluster.Spec.Draining = true
			case "delisted":
				cluster.Spec.Delisted = true
			case "unschedulable":
				node.Status.Conditions[0].Status = metav1.ConditionFalse
			case "unsupported":
				node.Status.CapabilitySnapshot.Runtime.WorkloadKinds = []string{"other"}
			case "native":
				job.Spec.Tasks[0].Workload.Template = &corev1.PodTemplateSpec{Spec: corev1.PodSpec{NodeSelector: map[string]string{"zone": "west"}}}
			}
			client := fake.NewSimpleClientset(cluster, node)
			if reason == "ambiguous" {
				other := cluster.DeepCopy()
				other.Name = "other"
				if _, err := client.RlinfV1alpha1().Clusters().Create(ctx, other, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			outage := errors.New("management API unavailable")
			resource := "clusters"
			if reason == "node-outage" {
				resource = "nodes"
			}
			if reason == "cluster-outage" || reason == "node-outage" {
				client.PrependReactor("list", resource, func(kubetesting.Action) (bool, runtime.Object, error) { return true, nil, outage })
			}
			jobs := NewJobClient(client)
			_, err := jobs.Create(ctx, job)
			if reason == "eligible" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if reason == "cluster-outage" || reason == "node-outage" {
				if !errors.Is(err, outage) || errors.Is(err, ErrConflict) {
					t.Fatalf("lost outage semantics: %v", err)
				}
			} else if !errors.Is(err, ErrConflict) {
				t.Fatalf("expected placement conflict, got %v", err)
			}
			if _, err := client.RlinfV1alpha1().Jobs().Get(ctx, job.Name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Fatalf("rejected restore created Job: %v", err)
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "create" && action.GetResource().Resource == "jobs" {
					t.Fatal("create attempted before validation succeeded")
				}
			}
			if reason == "cluster-outage" || reason == "node-outage" {
				client.ReactionChain = nil
				client.AddReactor("*", "*", kubetesting.ObjectReaction(client.Tracker()))
				if _, err := jobs.Create(ctx, job); err != nil {
					t.Fatalf("retry after recovery: %v", err)
				}
			}
		})
	}
}

func TestStoppedSnapshotRestoresSuspended(t *testing.T) {
	for _, suspended := range []bool{false, true} {
		saved := api.Job{Spec: api.JobSpec{Suspended: suspended, Tasks: []api.JobTaskTemplate{{Name: "worker"}}}, Status: api.JobStatus{Phase: api.JobPhaseStopped}}
		raw, err := json.Marshal(saved)
		if err != nil {
			t.Fatal(err)
		}
		job, err := buildJob(&Snapshot{Tenant: "a", Object: raw}, "saved", nil)
		if err != nil || !job.Spec.Suspended {
			t.Fatalf("source suspended=%t: got %v, %v", suspended, job, err)
		}
	}
}

func TestRestoreUsesReplacementSpecWithoutChangingSourceIdentity(t *testing.T) {
	source := &Snapshot{Tenant: "a", Object: json.RawMessage(`{"metadata":{"name":"saved","uid":"old","resourceVersion":"9","finalizers":["old"]},"spec":{"domain":"deleted","tags":[{"key":"old","values":["tag"]}],"tasks":[{"name":"previous","placement":{"nodeSelector":{"pool":"deleted"}}}]}}`)}
	replacement := &api.JobSpec{Domain: "available", Tasks: []api.JobTaskTemplate{{Name: "worker", TaskSpec: api.TaskSpec{
		Placement:      api.TaskPlacementSpec{NodeSelector: map[string]string{"pool": "online"}},
		DownstreamName: "previous-delivery", DrainRequests: []api.TaskDrainRequest{{OperationID: "old-drain"}},
	}}}}
	original := replacement.DeepCopy()
	job, err := buildJob(source, "saved", replacement)
	if err != nil {
		t.Fatal(err)
	}
	want := original.DeepCopy()
	want.Suspended = true
	want.Tasks[0].DownstreamName, want.Tasks[0].DrainRequests = "", nil
	if !reflect.DeepEqual(job.Spec, *want) || !reflect.DeepEqual(replacement, original) {
		t.Fatalf("restored spec=%+v, replacement after build=%+v", job.Spec, replacement)
	}
	if job.Name != "saved" || job.Labels[tenant.IDLabel] != "a" || job.UID != "" || job.ResourceVersion != "" || len(job.Finalizers) != 0 {
		t.Fatalf("unexpected restored identity: %+v", job.ObjectMeta)
	}
	replacement.Tasks[0].Placement.NodeSelector = map[string]string{"invalid key": "value"}
	if _, err := buildJob(source, "saved", replacement); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid replacement selector: got %v, want ErrInvalid", err)
	}
}

func TestRestoreMetadataOwnershipAndUnknownIntent(t *testing.T) {
	job := api.Job{ObjectMeta: metav1.ObjectMeta{Name: "source", Annotations: map[string]string{"rlark.io/display-name": "Training", "rlark.io/resource-id": "old-id", "custom": "keep"}, Labels: map[string]string{"rlark.io/job-type": "RL"}}, Spec: api.JobSpec{Tasks: []api.JobTaskTemplate{{Name: "worker", TaskSpec: api.TaskSpec{DownstreamName: "old-workload", DrainRequests: []api.TaskDrainRequest{{OperationID: "old-drain"}}}}}, Suspended: true}}
	tenant.SetIdentity(&job, "a", "subject-1", "alice")
	job.Labels[tenant.CreatedByAnnotation] = "foreign-label"
	raw, _ := json.Marshal(job)
	source := &Snapshot{Tenant: "a", Object: raw}
	result, err := buildJob(source, "target", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Annotations[tenant.CreatedByAnnotation] != "subject-1" || result.Annotations[tenant.CreatedByUsernameAnnotation] != "alice" || result.Labels[tenant.CreatedByAnnotation] != "" {
		t.Fatalf("restored creator metadata: labels=%v annotations=%v", result.Labels, result.Annotations)
	}
	if !result.Spec.Suspended || result.Annotations["rlark.io/resource-id"] != "" || result.Annotations["rlark.io/display-name"] != "Training" || result.Labels["rlark.io/job-type"] != "RL" || result.Name != "target" {
		t.Fatalf("unsafe metadata: %#v", result)
	}
	if result.Spec.Tasks[0].DownstreamName != "" || len(result.Spec.Tasks[0].DrainRequests) != 0 {
		t.Fatal("previous execution delivery or operation replayed")
	}
	job.OwnerReferences = []metav1.OwnerReference{{UID: "parent"}}
	source.Object, _ = json.Marshal(job)
	if _, err := buildJob(source, "target", nil); !errors.Is(err, ErrConflict) {
		t.Fatal("owned Job adopted")
	}
	source.Object = json.RawMessage(`{"spec":{"unknownDesiredField":true,"tasks":[{"name":"worker"}]}}`)
	if _, err := buildJob(source, "target", nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("unknown desired field silently lost")
	}
}

func TestRestorePreservesPlacementIntentAndRejectsInvalidSelectors(t *testing.T) {
	selector := map[string]string{"rlark.io/node-category-cloud": "true", "accelerator": "gpu-a,gpu-b"}
	pod := &corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		NodeName: "explicit-native-node", NodeSelector: map[string]string{"zone": "west"},
		Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{}}}}},
	}}
	job := api.Job{Spec: api.JobSpec{Tasks: []api.JobTaskTemplate{{Name: "worker", TaskSpec: api.TaskSpec{Placement: api.TaskPlacementSpec{NodeSelector: selector}, Workload: api.TaskWorkloadSpec{Template: pod}}}}}}
	raw, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := buildJob(&Snapshot{Tenant: "a", Object: raw}, "target", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored.Spec.Tasks[0].Placement.NodeSelector, selector) || !reflect.DeepEqual(restored.Spec.Tasks[0].Workload.Template, pod) {
		t.Fatal("restore resolved management descriptions or broadened native Pod constraints")
	}
	for _, invalid := range []map[string]string{{"rlark.io/node-category-cloud": "maybe"}, {"accelerator": "gpu-a,,gpu-b"}, {"invalid key": "value"}} {
		if nodemetadata.ValidateSelector(invalid) == nil {
			t.Fatal("fixture is valid")
		}
		job.Spec.Tasks[0].Placement.NodeSelector = invalid
		raw, _ = json.Marshal(job)
		if _, err := buildJob(&Snapshot{Tenant: "a", Object: raw}, "target", nil); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid selector accepted: %v", err)
		}
	}
}

func TestRestoreDoesNotReplayReservedSubdomainsOrSyncSwitch(t *testing.T) {
	keys := []string{"skip-sync", "internal.rlark.io/operation", "internal.rlinf.io/owner", "k8s.io/owner", "node.kubernetes.io/identity", "internal.k8s.io/state"}
	metadata := map[string]string{"example.org/description": "keep", "rlark.io/display-name": "Training", "rlark.io/job-type": "RL"}
	for _, key := range keys {
		metadata[key] = "do-not-replay"
	}
	job := api.Job{ObjectMeta: metav1.ObjectMeta{Labels: metadata, Annotations: metadata}, Spec: api.JobSpec{Tasks: []api.JobTaskTemplate{{Name: "worker"}}}}
	raw, _ := json.Marshal(job)
	restored, err := buildJob(&Snapshot{Tenant: "a", Object: raw}, "target", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if _, exists := restored.Labels[key]; exists {
			t.Fatalf("replayed label %q", key)
		}
		if _, exists := restored.Annotations[key]; exists {
			t.Fatalf("replayed annotation %q", key)
		}
	}
	if restored.Annotations["example.org/description"] != "keep" || restored.Annotations["rlark.io/display-name"] != "Training" || restored.Labels["rlark.io/job-type"] != "RL" {
		t.Fatal("user-owned metadata lost")
	}
}
