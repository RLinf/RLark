package rlarkframework

import (
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/deployment"
	"go.yaml.in/yaml/v2"
)

func TestDisposableStorageMeetsControlPlaneContract(t *testing.T) {
	var cfg deployment.DeployConfig
	if err := yaml.UnmarshalStrict([]byte("apiVersion: rlark.io/v1alpha1\nkind: DeployConfig\nplane: control\nkubernetes:\n  management-api: kubernetes\n"+DisposableStorageYAML()), &cfg); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Postgresql == nil || !cfg.Postgresql.Enabled {
		t.Fatal("disposable control plane lacks PostgreSQL")
	}
}
