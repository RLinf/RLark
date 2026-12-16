package component

import (
	"path/filepath"
	"testing"

	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/constants"
	"github.com/rlinf/rlark/apps/rlarkadm/pkg/component/types"
)

func TestDeploymentExamplesUseAppImages(t *testing.T) {
	for _, plane := range []string{"control", "data"} {
		t.Run(plane, func(t *testing.T) {
			cfg, err := types.LoadDeployConfig(filepath.Join("../../..", "rlark/docs/examples/deploy-"+plane+"-plane.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{
				constants.ComponentGateway:           "ghcr.io/rlinf/rlark-gateway:v0.1.1",
				constants.ComponentServer:            "ghcr.io/rlinf/rlark:v0.1.1",
				constants.ComponentControllerManager: "ghcr.io/rlinf/rlark:v0.1.1",
				constants.ComponentAgent:             "ghcr.io/rlinf/rlark:v0.1.1",
				constants.ComponentAgentNode:         "ghcr.io/rlinf/rlark:v0.1.1",
			}
			if plane == "control" {
				if err := cfg.Validate(); err != nil {
					t.Fatalf("control-plane example must satisfy storage contract: %v", err)
				}
			}
			seen := 0
			for _, c := range ComponentsForPlane(cfg) {
				image, ok := want[c.Name]
				if !ok {
					continue
				}
				seen++
				dep := Deployment(cfg, &c)
				container := dep.Spec.Template.Spec.Containers[0]
				if container.Image != image {
					t.Errorf("%s image = %q, want %q", c.Name, container.Image, image)
				}
				if len(container.Command) != 1 || filepath.Dir(container.Command[0]) != "/usr/local/bin" {
					t.Errorf("%s command = %v", c.Name, container.Command)
				}
			}
			count := 3
			if plane == "data" {
				count = 2
			}
			if seen != count {
				t.Fatalf("checked %d app components, want %d", seen, count)
			}
			if plane == "data" && rlarkImage(cfg) != "ghcr.io/rlinf/rlark:v0.1.1" {
				t.Fatal("network sidecar and tools must use the core image")
			}
		})
	}
}
