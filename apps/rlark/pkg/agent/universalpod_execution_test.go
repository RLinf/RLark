package agent

import (
	"context"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/spf13/pflag"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDockerOwnershipTokenPersistsAndRejectsUnsafeState(t *testing.T) {
	dir := t.TempDir()
	first, err := dockerOwnershipToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := dockerOwnershipToken(dir)
	if err != nil || first != second {
		t.Fatalf("token changed: %v", err)
	}
	path := filepath.Join(dir, "docker-owner-token")
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := dockerOwnershipToken(dir); err == nil {
		t.Fatal("accepted public owner token")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dockerOwnershipToken(dir); err == nil {
		t.Fatal("accepted malformed owner token")
	}
}

func TestNodeExecutionWorkerDoesNotBlockHeartbeatAndJoins(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, stopped := make(chan struct{}), make(chan struct{})
	heartbeats := 0
	deps := nodeServiceDependencies{
		newInstance: func() (string, error) { return "session", nil },
		request: func(_ context.Context, method, path, _ string, _ any, out any) error {
			if path == "/session" && method == http.MethodPost {
				r := out.(*apis.NodeSessionResponse)
				r.Session = "session"
				r.Desired = apis.NodeDesired{UID: "node"}
			}
			if path == "/heartbeat" {
				heartbeats++
			}
			if path == "/session" && method == http.MethodDelete {
				select {
				case <-stopped:
				default:
					t.Error("session released before worker joined")
				}
			}
			return nil
		},
		labels:      func(apis.NodeDesired) (map[string]string, *api.NodeLabelsStatus) { return nil, nil },
		annotations: func(apis.NodeDesired) (map[string]string, *api.NodeAnnotationsStatus) { return nil, nil },
		backend:     func(context.Context) api.NodeBackendObservation { return api.NodeBackendObservation{} },
		ready:       func(bool) {}, jitter: func() float64 { return 0 },
		execute: func(ctx context.Context, _ string, _ apis.NodeDesired) error {
			close(started)
			<-ctx.Done()
			close(stopped)
			return ctx.Err()
		},
		wait: func(context.Context, time.Duration) error {
			if heartbeats == 0 {
				<-started
				return nil
			}
			cancel()
			return ctx.Err()
		},
	}
	if err := runNodeServiceLoop(ctx, deps); err != nil {
		t.Fatal(err)
	}
	if heartbeats == 0 {
		t.Fatal("slow Engine blocked heartbeat")
	}
	select {
	case <-stopped:
	default:
		t.Fatal("worker not joined")
	}
}

func TestDockerExecutionConfigRequiresExplicitRuntimeEndpoint(t *testing.T) {
	config := DefaultConfig()
	config.DockerExecutionEnabled = true
	if config.Validate() == nil {
		t.Fatal("Kubernetes execution enabled")
	}
	config.AgentType = "docker"
	config.Mode = "node"
	if config.Validate() == nil {
		t.Fatal("execution enabled without endpoint")
	}
	config.DockerEndpoint = "unix:///var/run/docker.sock"
	config.ClientConfig.ClientCertPath, config.ClientConfig.ClientKeyPath, config.ClientConfig.CAPath = "node.crt", "node.key", "ca.crt"
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDockerExecutionStartupFileAndCLIOptOut(t *testing.T) {
	path := startupFile(t, "version: v1\noptions:\n  mode: node\n  agent-type: docker\n  docker-endpoint: unix:///var/run/docker.sock\n  docker-execution-enabled: true\n")
	flags := func(optOut bool) *pflag.FlagSet {
		config := DefaultConfig()
		fs := pflag.NewFlagSet("docker", pflag.ContinueOnError)
		config.SetupFlags(fs)
		args := []string{"--client-cert=node.crt", "--client-key=node.key"}
		if optOut {
			args = append(args, "--docker-execution-enabled=false")
		}
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return fs
	}
	loaded, err := LoadStartupConfig(path, flags(false))
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Config.DockerExecutionEnabled {
		t.Fatal("file execution opt-in ignored")
	}
	loaded, err = LoadStartupConfig(path, flags(true))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Config.DockerExecutionEnabled {
		t.Fatal("CLI opt-out ignored")
	}
}
