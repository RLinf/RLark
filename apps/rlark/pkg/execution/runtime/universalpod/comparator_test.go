package universalpod

import (
	"encoding/json"
	"testing"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/coordination/coordinator"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	definition "github.com/rlinf/rlark/apps/rlark/pkg/execution/workload/universalpod"
	unit "github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	corev1 "k8s.io/api/core/v1"
)

var _ coordinator.ObjectComparator = Comparator{}

func TestComparatorPreservesContainerGroupProjection(t *testing.T) {
	defaults, err := unit.NewTemplateDefaults()
	if err != nil {
		t.Fatal(err)
	}
	pod := providerPod(time.Now())
	pod.Spec.Template.Spec.Containers = []corev1.Container{
		{Name: "main", Image: "example:v1", Ports: []corev1.ContainerPort{{ContainerPort: 8080}}},
		{Name: "sidecar", Image: "sidecar:v1"},
	}
	desired := definition.Desired(definition.Definition{Task: pod.Spec.Task, Unit: pod.Spec.Unit, Template: *pod.Spec.Template.DeepCopy()}, pod.Namespace, pod.Name)
	for _, tt := range []struct {
		name     string
		mutate   func(*api.UniversalPod)
		revision runtime.ExecutionRevision
		want     bool
	}{
		{name: "same group", want: true},
		{name: "different execution revision", revision: runtime.ExecutionRevision{RuntimeID: "other", ExecutableDigest: "changed", BindingRevision: "changed"}, want: true},
		{name: "defaulted protocol", mutate: func(p *api.UniversalPod) { p.Spec.Template.Spec.Containers[0].Ports[0].Protocol = corev1.ProtocolTCP }, want: true},
		{name: "run and observation changed", mutate: func(p *api.UniversalPod) { p.Spec.Execution.Version++; p.Status.Observation = nil }, want: true},
		{name: "main image changed", mutate: func(p *api.UniversalPod) { p.Spec.Template.Spec.Containers[0].Image = "example:v2" }},
		{name: "sidecar image changed", mutate: func(p *api.UniversalPod) { p.Spec.Template.Spec.Containers[1].Image = "sidecar:v2" }},
		{name: "Task generation changed", mutate: func(p *api.UniversalPod) { p.Spec.Task.Generation++ }},
		{name: "Task incarnation changed", mutate: func(p *api.UniversalPod) { p.Spec.Task.UID = "replacement" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current := pod.DeepCopy()
			if tt.mutate != nil {
				tt.mutate(current)
			}
			data, err := json.Marshal(current)
			if err != nil {
				t.Fatal(err)
			}
			got, err := (Comparator{Defaults: defaults}).Equal(runtime.TypedManifest{Type: definition.Kind, Object: data}, desired, tt.revision)
			if err != nil || got != tt.want {
				t.Fatalf("equal=%v want=%v err=%v", got, tt.want, err)
			}
		})
	}
	if _, err := (Comparator{Defaults: defaults}).Equal(runtime.TypedManifest{Type: definition.Kind, Object: []byte(`{"spec":`)}, desired, runtime.ExecutionRevision{}); err == nil {
		t.Fatal("invalid persisted JSON accepted")
	}
}
