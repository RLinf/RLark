package v1alpha1

import "testing"

func TestValidateNodeLabels(t *testing.T) {
	for _, key := range []string{"rlark.io/enabled", "node.kubernetes.io/role", "k8s.io/test", "x.rlark.io/identity", "bad key"} {
		if err := ValidateNodeLabels(map[string]string{key: "true"}); err == nil {
			t.Errorf("accepted key %q", key)
		}
	}
	if err := ValidateNodeLabels(map[string]string{"example.com/group": "test", "location": "", "role": "worker"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateNodeLabels(map[string]string{"location": "bad value"}); err == nil {
		t.Fatal("accepted invalid value")
	}
}

func TestNodeLabelsRevision(t *testing.T) {
	if NodeLabelsRevision(nil) != NodeLabelsRevision(map[string]string{}) {
		t.Fatal("empty revisions differ")
	}
	if NodeLabelsRevision(map[string]string{"a": "1", "b": "2"}) != NodeLabelsRevision(map[string]string{"b": "2", "a": "1"}) {
		t.Fatal("order changes revision")
	}
	if NodeLabelsRevision(map[string]string{"a": "1"}) == NodeLabelsRevision(map[string]string{"a": "2"}) {
		t.Fatal("value not reflected in revision")
	}
}
