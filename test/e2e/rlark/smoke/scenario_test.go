package smoke

import (
	"testing"

	shared "github.com/rlinf/rlark/test/e2e/framework"
)

func TestLoadInputRequiresImmutableScenarioImages(t *testing.T) {
	t.Setenv("RLARK_SMOKE_IMAGE", "rlark:latest")
	t.Setenv("RLARK_SMOKE_UI_IMAGE", "rlark-ui:test")
	t.Setenv("RLARK_SMOKE_GATEWAY_IMAGE", "rlark-gateway:test")
	if _, err := LoadInput(shared.Config{RepoRoot: t.TempDir()}); err == nil {
		t.Fatal("mutable latest image was accepted")
	}
}

func TestLoadInputAcceptsDigests(t *testing.T) {
	t.Setenv("RLARK_SMOKE_IMAGE", "example/rlark@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	t.Setenv("RLARK_SMOKE_UI_IMAGE", "example/ui@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	t.Setenv("RLARK_SMOKE_GATEWAY_IMAGE", "example/gateway@sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc")
	if _, err := LoadInput(shared.Config{RepoRoot: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
}

func TestLoadInputRequiresSeparateGatewayImage(t *testing.T) {
	t.Setenv("RLARK_SMOKE_IMAGE", "rlark:test")
	t.Setenv("RLARK_SMOKE_UI_IMAGE", "rlark-ui:test")
	for _, image := range []string{"", "rlark-gateway:latest"} {
		t.Setenv("RLARK_SMOKE_GATEWAY_IMAGE", image)
		if _, err := LoadInput(shared.Config{RepoRoot: t.TempDir()}); err == nil {
			t.Fatalf("invalid Gateway image %q accepted", image)
		}
	}
}
