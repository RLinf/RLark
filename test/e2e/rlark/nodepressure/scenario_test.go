package nodepressure

import (
	"testing"

	shared "github.com/rlinf/rlark/test/e2e/framework"
)

func TestLoadInputRequiresSeparateGatewayImage(t *testing.T) {
	t.Setenv("RLARK_NODE_PRESSURE_IMAGE", "rlark:test")
	t.Setenv("RLARK_NODE_PRESSURE_UI_IMAGE", "rlark-ui:test")
	for _, image := range []string{"", "rlark-gateway:latest"} {
		t.Setenv("RLARK_NODE_PRESSURE_GATEWAY_IMAGE", image)
		if _, err := LoadInput(shared.Config{RepoRoot: t.TempDir()}); err == nil {
			t.Fatalf("invalid Gateway image %q accepted", image)
		}
	}
	t.Setenv("RLARK_NODE_PRESSURE_GATEWAY_IMAGE", "rlark-gateway:test")
	if _, err := LoadInput(shared.Config{RepoRoot: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
}
