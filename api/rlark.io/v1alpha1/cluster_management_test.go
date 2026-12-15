package v1alpha1

import "testing"

func TestEffectiveClusterManagementMode(t *testing.T) {
	for _, mode := range []ClusterManagementMode{"", ClusterManagementModeClusterAgent, ClusterManagementModeNodeOnly, "invalid"} {
		want := mode
		if want == "" {
			want = ClusterManagementModeClusterAgent
		}
		spec := ClusterSpec{ManagementMode: mode}
		if got := spec.EffectiveManagementMode(); got != want {
			t.Fatalf("mode %q: got %q, want %q", mode, got, want)
		}
		if spec.ManagementMode != mode {
			t.Fatal("normalization mutated the object")
		}
	}
}
