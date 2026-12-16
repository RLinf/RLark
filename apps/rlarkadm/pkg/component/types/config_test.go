package types

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/deployment"
)

func TestDeployConfigUsesSharedContract(t *testing.T) {
	// Assignment in both directions proves these are aliases, not duplicate DTOs.
	core := &deployment.DeployConfig{
		APIVersion:          "rlark.io/v1alpha1",
		Kind:                "DeployConfig",
		Plane:               deployment.PlaneData,
		ControlPlaneAddress: "https://control.example:8443",
		Kubernetes:          &deployment.KubernetesEnv{AgentImage: "rlark:test", ImagePullPolicy: "Never"},
	}
	toAdmin := func(cfg *deployment.DeployConfig) *DeployConfig { return cfg }
	toShared := func(cfg *DeployConfig) *deployment.DeployConfig { return cfg }
	admin := toAdmin(core)
	shared := toShared(admin)
	if shared != core {
		t.Fatal("configuration identity changed")
	}
	data, err := json.Marshal(admin)
	if err != nil {
		t.Fatal(err)
	}
	var decoded deployment.DeployConfig
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(core, &decoded) {
		t.Fatalf("configuration wire round trip changed: %s", data)
	}
	if admin.SSHServerAddress() != "client@control.example:2222" || admin.ImagePullPolicy() != "Never" {
		t.Fatal("shared configuration defaults or methods changed")
	}
}

func TestLoadDeployConfigRetainsStrictLoading(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deployment.yaml")
	if err := os.WriteFile(path, []byte("kind: DeployConfig\nunknown-field: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDeployConfig(path); err == nil {
		t.Fatal("unknown fields must still be rejected")
	}
	if err := os.WriteFile(path, []byte("kind: DeployConfig\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadDeployConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("loading must not silently default away validation failures")
	}
}
