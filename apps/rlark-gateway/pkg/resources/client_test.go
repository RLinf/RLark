package resources

import (
	"context"
	"errors"
	"testing"

	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestUpdatePreservesFailureAndRecoversWithCurrentVersion(t *testing.T) {
	failure := errors.New("read unavailable")
	readErr := failure
	writes := 0
	type requestKey struct{}
	ctx := context.WithValue(context.Background(), requestKey{}, "request")
	client := Client[rlarkiov1alpha1.Task]{
		Get: func(got context.Context, ns, name string, _ metav1.GetOptions) (*rlarkiov1alpha1.Task, error) {
			if got != ctx || ns != "tenant" || name != "task" {
				t.Fatal("read arguments changed")
			}
			return &rlarkiov1alpha1.Task{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "42"}}, readErr
		},
		Update: func(got context.Context, ns string, task *rlarkiov1alpha1.Task, _ metav1.UpdateOptions) (*rlarkiov1alpha1.Task, error) {
			writes++
			if got != ctx || ns != "tenant" || task.ResourceVersion != "42" {
				t.Fatal("update arguments changed")
			}
			return task, nil
		},
	}
	accessor := client.Accessor()
	body := []byte(`{"metadata":{"name":"task","resourceVersion":"stale"}}`)
	if _, err := accessor.Update(ctx, "tenant", "task", body); !errors.Is(err, failure) || writes != 0 {
		t.Fatalf("failed read: err=%v writes=%d", err, writes)
	}
	readErr = nil
	if _, err := accessor.Update(ctx, "tenant", "task", []byte(`{`)); err == nil || writes != 0 {
		t.Fatalf("invalid body: err=%v writes=%d", err, writes)
	}
	if _, err := accessor.Update(ctx, "tenant", "task", body); err != nil || writes != 1 {
		t.Fatalf("recovered update: err=%v writes=%d", err, writes)
	}
}
