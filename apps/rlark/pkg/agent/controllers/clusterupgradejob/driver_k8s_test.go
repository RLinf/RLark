package clusterupgradejob

import (
	"context"
	"reflect"
	"testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestUpgradeWorkerCommandAndImageCompatibility(t *testing.T) {
	for _, image := range []string{"registry/rlarkadm:v1", "registry/rlark-upgrade:v0"} {
		t.Run(image, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := batchv1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			client := fake.NewClientBuilder().WithScheme(scheme).Build()
			driver := NewK8sDriver(client, "cluster")
			job := &rlarkv1alpha1.ClusterUpgradeJob{ObjectMeta: metav1.ObjectMeta{Name: "test"}}
			job.Spec.Image = image
			ctx := context.Background()
			name, err := driver.StartUpgrade(ctx, job, "previous/image:v0", "config")
			if err != nil {
				t.Fatal(err)
			}
			var created batchv1.Job
			key := types.NamespacedName{Namespace: StateStoreNamespace, Name: name}
			if err := client.Get(ctx, key, &created); err != nil {
				t.Fatal(err)
			}
			container := created.Spec.Template.Spec.Containers[0]
			if container.Image != image || !reflect.DeepEqual(container.Command, []string{"/usr/local/bin/rlark-upgrade"}) {
				t.Fatalf("worker image/command changed: %s %v", container.Image, container.Command)
			}
			if container.Env[0].Value != image || container.Env[1].Value != "previous/image:v0" {
				t.Fatal("target/rollback reference changed")
			}
			// Restart resumes the existing Job without rewriting an older template.
			created.Spec.Template.Spec.Containers[0].Command = nil
			if err := client.Update(ctx, &created); err != nil {
				t.Fatal(err)
			}
			resumed, err := driver.StartUpgrade(ctx, job, "other/image:v1", "other-config")
			if err != nil || resumed != name {
				t.Fatalf("resume: %s %v", resumed, err)
			}
			if err := client.Get(ctx, key, &created); err != nil {
				t.Fatal(err)
			}
			if len(created.Spec.Template.Spec.Containers[0].Command) != 0 {
				t.Fatal("existing worker Job rewritten")
			}
		})
	}
}
