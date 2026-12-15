package universalpod

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestTemplateDefaultsUseSchemaWithoutMutatingInput(t *testing.T) {
	d, err := NewTemplateDefaults()
	if err != nil {
		t.Fatal(err)
	}
	input := corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "main", Image: "busybox", Ports: []corev1.ContainerPort{{ContainerPort: 8080}}}}, Volumes: []corev1.Volume{{Name: "disk", VolumeSource: corev1.VolumeSource{RBD: &corev1.RBDVolumeSource{CephMonitors: []string{"monitor"}, RBDImage: "disk"}}}}}}
	before := input.DeepCopy()
	got, err := d.Apply(input)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(&input, before) {
		t.Fatal("defaulting mutated caller input")
	}
	if got.Spec.Containers[0].Ports[0].Protocol != corev1.ProtocolTCP || got.Spec.Volumes[0].RBD.RBDPool != "rbd" {
		t.Fatal("defaults do not match shipped CRD")
	}
	again, err := d.Apply(got)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, again) {
		t.Fatal("defaulting is not idempotent")
	}
}
