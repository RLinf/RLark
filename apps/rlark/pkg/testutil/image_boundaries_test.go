package testutil

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Kubernetes command overrides the image entrypoint. An older Agent supplies
// no command, so the unified administration image is not a bootstrap worker.
func TestUpgradeImageEntrypointMigrationContract(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../.."))
	data, err := os.ReadFile(filepath.Join(root, "apps/rlarkadm/Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	var entrypoint []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "ENTRYPOINT ") {
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "ENTRYPOINT ")), &entrypoint); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name            string
		command         []string
		imageEntrypoint []string
		want            string
	}{
		{"old Agent with dedicated worker", nil, []string{"/usr/local/bin/rlark-upgrade"}, "/usr/local/bin/rlark-upgrade"},
		{"old Agent with unified image is not supported", nil, entrypoint, "/usr/local/bin/rlarkadm"},
		{"updated Agent with unified image", []string{"/usr/local/bin/rlark-upgrade"}, entrypoint, "/usr/local/bin/rlark-upgrade"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			effective := tc.command
			if len(effective) == 0 {
				effective = tc.imageEntrypoint
			}
			if len(effective) != 1 || effective[0] != tc.want {
				t.Fatalf("effective command = %v, want %s", effective, tc.want)
			}
		})
	}
	for _, path := range []string{"apps/rlark/docs/admin-guide/upgrade.md", "apps/rlark/docs/zh/admin-guide/upgrade.md"} {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		for _, required := range []string{"command", "/usr/local/bin/rlark-upgrade", "agent-image", "rollout"} {
			if !strings.Contains(string(data), required) {
				t.Errorf("%s lacks migration prerequisite %s", path, required)
			}
		}
	}
}

func TestImageApplicationBoundaries(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source tree")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../.."))
	for _, tc := range []struct {
		path      string
		binaries  []string
		forbidden []string
	}{
		{"apps/rlark/Dockerfile", []string{"server", "controller-manager", "agent", "network-sidecar", "rlark-tools"}, []string{"apps/rlark-gateway", "apps/rlarkadm"}},
		{"apps/rlark-gateway/Dockerfile", []string{"gateway"}, []string{"apps/rlarkadm"}},
		{"apps/rlarkadm/Dockerfile", []string{"rlarkadm", "rlarkctl", "rlark-upgrade"}, []string{"apps/rlark-gateway"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root, tc.path))
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			for _, forbidden := range tc.forbidden {
				if strings.Contains(text, forbidden) {
					t.Errorf("image must not depend on %s", forbidden)
				}
			}
			var binaries []string
			for _, line := range strings.Split(text, "\n") {
				fields := strings.Fields(line)
				if len(fields) == 4 && fields[0] == "COPY" && fields[1] == "--from=builder" {
					binaries = append(binaries, filepath.Base(fields[3]))
					if fields[3] != "/usr/local/bin/"+filepath.Base(fields[2]) {
						t.Errorf("binary path changed: %s", line)
					}
				}
			}
			if strings.Join(binaries, ",") != strings.Join(tc.binaries, ",") {
				t.Errorf("binaries = %v, want %v", binaries, tc.binaries)
			}
			if strings.Contains(text, "dl.k8s.io") && !strings.Contains(text, "/bin/linux/${TARGETARCH}/kubectl") {
				t.Error("kubectl must match the target image architecture")
			}
		})
	}
}

func TestDeploymentDocumentationImageCoordinates(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../.."))
	for _, path := range []string{"apps/rlark/docs/deployment.md", "apps/rlark/docs/zh/deployment.md"} {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if strings.Contains(text, "ghcr.io/rlinf/rlark/<image>") {
			t.Errorf("%s contains an extra repository path segment", path)
		}
		for _, required := range []string{"ghcr.io/rlinf/<image>:<version>", "rlinf/<image>:latest", "images.gateway=rlinf/rlark-gateway:latest"} {
			if !strings.Contains(text, required) {
				t.Errorf("%s lacks image contract %s", path, required)
			}
		}
	}
}
