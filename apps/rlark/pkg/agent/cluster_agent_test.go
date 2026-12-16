package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/client-go/rest"
)

func TestResolveKubernetesSidecarCapability(t *testing.T) {
	for _, tt := range []struct {
		name, mode, legacy, version string
		wantNative                  bool
		wantProbes                  int
	}{
		{"auto older cluster", "auto", "", "v1.28.0", false, 1},
		{"auto native cluster", "auto", "", "v1.29.0", true, 1},
		{"legacy disabled", "auto", "false", "v1.29.0", false, 0},
		{"legacy true still discovers", "auto", "true", "v1.28.0", false, 1},
		{"explicit disabled", "disabled", "", "v1.29.0", false, 0},
		{"explicit enabled overrides legacy", "enabled", "false", "v1.28.0", true, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(legacySidecarContainersEnv, tt.legacy)
			probes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/version" {
					t.Errorf("unexpected capability request: %s", req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				probes++
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"gitVersion":"` + tt.version + `"}`))
			}))
			defer server.Close()
			c := &clusterAgent{a: NewAgent(Config{SidecarContainers: tt.mode})}
			capabilities, err := c.resolveKubernetesCapabilities(context.Background(), &rest.Config{Host: server.URL})
			if err != nil || capabilities.NativeSidecarContainers != tt.wantNative || probes != tt.wantProbes {
				t.Fatalf("capabilities=%v err=%v probes=%d, want native=%v probes=%d", capabilities, err, probes, tt.wantNative, tt.wantProbes)
			}
		})
	}
}
