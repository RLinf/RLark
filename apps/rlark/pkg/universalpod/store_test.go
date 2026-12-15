package universalpod

import (
	"context"
	"errors"
	"testing"

	generatedfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clienttesting "k8s.io/client-go/testing"
)

func TestStoreRejectsUnfencedMutations(t *testing.T) {
	ctx := context.Background()
	pod := validPod()
	c := generatedfake.NewSimpleClientset(pod)
	s, err := NewStore(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*api.UniversalPod){func(p *api.UniversalPod) { p.UID = "" }, func(p *api.UniversalPod) { p.ResourceVersion = "" }, func(p *api.UniversalPod) { p.UID = "different" }, func(p *api.UniversalPod) { p.ResourceVersion = "stale" }} {
		p := pod.DeepCopy()
		change(p)
		p.Spec.Execution.Stopped = true
		p.Spec.Execution.Version++
		if _, err := s.Update(ctx, p); err == nil {
			t.Fatal("unfenced desired write accepted")
		}
		p.Status.Observation = new(api.UniversalPodObservation)
		if _, err := s.UpdateStatus(ctx, p); err == nil {
			t.Fatal("unfenced status write accepted")
		}
	}
	var checked bool
	c.PrependReactor("delete", "universalpods", func(a clienttesting.Action) (bool, runtime.Object, error) {
		opts := a.(clienttesting.DeleteAction).GetDeleteOptions()
		if opts.Preconditions == nil || opts.Preconditions.UID == nil || *opts.Preconditions.UID != pod.UID || opts.Preconditions.ResourceVersion == nil || *opts.Preconditions.ResourceVersion != pod.ResourceVersion {
			t.Fatal("delete missing CAS preconditions")
		}
		checked = true
		return true, nil, nil
	})
	if err := s.Delete(ctx, pod); err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Fatal("delete not submitted")
	}
}

func TestStorePaginationFailureReturnsNoPartialInventory(t *testing.T) {
	want := errors.New("second page failed")
	c := generatedfake.NewSimpleClientset()
	calls := 0
	c.PrependReactor("list", "universalpods", func(a clienttesting.Action) (bool, runtime.Object, error) {
		calls++
		opts := a.(interface{ GetListOptions() metav1.ListOptions }).GetListOptions()
		if calls == 1 {
			if opts.Limit != 500 {
				t.Fatal("missing page bound")
			}
			return true, &api.UniversalPodList{ListMeta: metav1.ListMeta{Continue: "next"}, Items: []api.UniversalPod{*validPod()}}, nil
		}
		if opts.Continue != "next" {
			t.Fatal("continuation missing")
		}
		return true, nil, want
	})
	s, err := NewStore(c)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.List(context.Background(), "scope")
	if !errors.Is(err, want) || len(got) != 0 || calls != 2 {
		t.Fatalf("partial inventory leaked: %d %v", len(got), err)
	}
}
