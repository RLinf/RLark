package nodemetadata

import (
	"maps"
	"reflect"
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestDiscoveryOwnsOnlyItsIndexes(t *testing.T) {
	native := map[string]string{Enabled: "true", "rlark.io/tenant-id": "foreign", "rlark.io/cluster-id": "foreign", "rlark.io/city": "backend", "kubernetes.io/hostname": "native"}
	got := DiscoveryLabels(native, "kubernetes")
	want := map[string]string{Enabled: "true", v1alpha1.LabelAgentType: "kubernetes"}
	if !maps.Equal(got, want) {
		t.Fatalf("discovery indexes = %#v", got)
	}
	current := map[string]string{Enabled: "stale", "rlark.io/tenant-id": "tenant", "rlark.io/cluster-id": "cluster", "rlark.io/city": "legacy"}
	before := maps.Clone(current)
	merged := MergeDiscoveryLabels(current, got)
	if merged["rlark.io/tenant-id"] != "tenant" || merged["rlark.io/city"] != "legacy" || !maps.Equal(current, before) {
		t.Fatal("discovery changed another writer or its input")
	}
	delete(got, Enabled)
	if _, exists := MergeDiscoveryLabels(merged, got)[Enabled]; exists {
		t.Fatal("missing owned projection retained a stale value")
	}
}

func TestManagementProtectedKeysRejectSetChangeAndRemoval(t *testing.T) {
	for _, key := range []string{"rlark.io/tenant-id", "rlark.io/created-by", "rlark.io/cluster-id", "rlark.io/agent-type", Enabled, Unschedulable, StaleSince, SkipSync, LabelsOwner, AnnotationsOwner, "sub.rlark.io/unknown", "kubernetes.io/hostname"} {
		t.Run(key, func(t *testing.T) {
			for _, annotations := range []bool{false, true} {
				check := func(old, next map[string]string) error {
					if annotations {
						return ValidateManagementChange(nil, nil, old, next)
					}
					return ValidateManagementChange(old, next, nil, nil)
				}
				value := map[string]string{key: "legacy"}
				if err := check(value, maps.Clone(value)); err != nil {
					t.Fatalf("unchanged legacy rejected: %v", err)
				}
				for _, pair := range [][2]map[string]string{{nil, value}, {value, {key: "new"}}, {value, nil}, {value, {key: ""}}} {
					if err := check(pair[0], pair[1]); err == nil {
						t.Fatalf("protected mutation accepted: %#v", pair)
					}
				}
			}
		})
	}
}

func TestDescriptionEditsStayInAnnotations(t *testing.T) {
	for _, key := range []string{"rlark.io/city", "rlark.io/region", "rlark.io/gpu-model", "rlark.io/device-model"} {
		if err := ValidateManagementChange(nil, nil, map[string]string{key: "old"}, map[string]string{key: ""}); err != nil {
			t.Fatal(err)
		}
		if err := ValidateManagementChange(nil, map[string]string{key: "new"}, nil, nil); err == nil {
			t.Fatalf("description imported into labels: %s", key)
		}
	}
	for _, value := range []string{"true", "false"} {
		if err := ValidateManagementChange(nil, nil, nil, map[string]string{"rlark.io/node-category-cloud": value}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ValidateManagementChange(nil, nil, nil, map[string]string{"rlark.io/node-category-cloud": "yes"}); err == nil {
		t.Fatal("invalid classification accepted")
	}
}

func TestRelayValidatesSetAndDeleteWithoutMutatingPatch(t *testing.T) {
	for _, key := range []string{Enabled, "rlark.io/tenant-id", Unschedulable, "other.rlark.io/key", "kubernetes.io/hostname", "x.k8s.io/key", SkipSync, "invalid key"} {
		for _, value := range []any{"true", nil} {
			if err := ValidateRelayLabels(map[string]any{key: value, "example.com/ok": "value"}); err == nil {
				t.Fatalf("relay accepted %s=%v", key, value)
			}
		}
	}
	patch := map[string]any{"example.com/pool": "training", "old": nil, "empty": ""}
	before := maps.Clone(patch)
	if err := ValidateRelayLabels(patch); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(patch, before) {
		t.Fatal("validation changed caller patch")
	}
	for _, value := range []any{true, 2, []string{"a"}, map[string]string{"a": "b"}} {
		if err := ValidateRelayLabels(map[string]any{"key": value}); err == nil {
			t.Fatalf("non-string label accepted: %v", value)
		}
	}
}
