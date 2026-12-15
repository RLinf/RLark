package agent

import (
	"os"
	"path/filepath"
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

func TestLocalNodeServiceLabelsRecoverAndDelete(t *testing.T) {
	dir := t.TempDir()
	i := apis.NodeServiceIdentity{ClusterID: "lab", NodeID: "machine", Runtime: v1alpha1.AgentTypeRaw}
	d := apis.NodeDesired{UID: "object", Generation: 1, NodeLabels: map[string]string{"team": "a"}}
	labels, status := maintainLocalNodeLabels(dir, i, d)
	require.Equal(t, v1alpha1.NodeLabelsApplied, status.State)
	require.Equal(t, "a", labels["team"])
	labels, status = maintainLocalNodeLabels(dir, i, d)
	require.Equal(t, v1alpha1.NodeLabelsApplied, status.State)
	require.Equal(t, "a", labels["team"])
	d.Generation++
	d.NodeLabels = nil
	labels, status = maintainLocalNodeLabels(dir, i, d)
	require.Equal(t, v1alpha1.NodeLabelsApplied, status.State)
	require.Empty(t, labels)
	d.UID = "replacement"
	_, status = maintainLocalNodeLabels(dir, i, d)
	require.Equal(t, v1alpha1.NodeLabelsConflict, status.State)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "node-labels.json"), []byte("broken"), 0600))
	_, status = maintainLocalNodeLabels(dir, i, d)
	require.Equal(t, v1alpha1.NodeLabelsConflict, status.State)
}

func TestNodeServiceConfigWithoutLocalKubernetes(t *testing.T) {
	for _, runtime := range []string{"docker", "raw"} {
		c := DefaultConfig()
		c.AgentType, c.Mode = runtime, "node"
		c.ClientConfig.ServerAddress = "https://server.example"
		c.ClientConfig.ClientCertPath, c.ClientConfig.ClientKeyPath = "node.crt", "node.key"
		c.NodeName = ""
		require.NoError(t, c.Validate())
		c.Mode = "cluster"
		require.Error(t, c.Validate())
	}
}

func TestLocalNodeServiceInvalidLabelsPreserveState(t *testing.T) {
	for _, runtime := range []v1alpha1.AgentType{v1alpha1.AgentTypeDocker, v1alpha1.AgentTypeRaw} {
		t.Run(string(runtime), func(t *testing.T) {
			dir := t.TempDir()
			identity := apis.NodeServiceIdentity{ClusterID: "lab", NodeID: "machine", Runtime: runtime}
			desired := apis.NodeDesired{UID: "object", Generation: 1, NodeLabels: map[string]string{"team": "a"}}
			_, status := maintainLocalNodeLabels(dir, identity, desired)
			require.Equal(t, v1alpha1.NodeLabelsApplied, status.State)
			path := filepath.Join(dir, "node-labels.json")
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			for _, labels := range []map[string]string{{"bad key": "value"}, {"team": "bad value"}, {"rlark.io/enabled": "true"}} {
				desired.Generation++
				desired.NodeLabels = labels
				observed, status := maintainLocalNodeLabels(dir, identity, desired)
				require.Equal(t, v1alpha1.NodeLabelsConflict, status.State)
				require.Equal(t, "InvalidNodeLabels", status.Reason)
				require.Equal(t, map[string]string{"team": "a"}, observed)
				after, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, before, after)
			}
		})
	}
}

func TestNodeServiceStartupFileAndUnsupportedOptions(t *testing.T) {
	for _, kind := range []string{"raw", "docker"} {
		t.Run(kind, func(t *testing.T) {
			for _, option := range []string{"", "--node-name=untrusted", "--kubeconfig=local", "--image=tools", "--image-pull-enabled=true", "--sidecar-containers=auto", "--sidecar-containers=enabled", "--sidecar-containers=disabled"} {
				c := DefaultConfig()
				fs := pflag.NewFlagSet("node-service", pflag.ContinueOnError)
				c.SetupFlags(fs)
				args := []string{"--mode=node", "--agent-type=" + kind, "--client-cert=node.crt", "--client-key=node.key"}
				if option != "" {
					args = append(args, option)
				}
				require.NoError(t, fs.Parse(args))
				path := startupFile(t, "version: v1\noptions:\n  node-state-dir: private-state\n")
				effective, err := LoadStartupConfig(path, fs)
				if option != "" {
					require.Error(t, err)
					continue
				}
				require.NoError(t, err)
				require.Equal(t, filepath.Join(filepath.Dir(path), "private-state"), effective.Config.NodeStateDir)
				require.False(t, effective.Config.ImagePullEnabled)
			}
		})
	}
}

func TestNodeServiceRejectsSidecarStartupYAML(t *testing.T) {
	for _, kind := range []string{"raw", "docker"} {
		for _, mode := range []string{"auto", "enabled", "disabled"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				path := startupFile(t, "version: v1\noptions:\n  mode: node\n  agent-type: "+kind+"\n  client-cert: node.crt\n  client-key: node.key\n  sidecar-containers: "+mode+"\n")
				_, err := LoadStartupConfig(path, nil)
				require.ErrorContains(t, err, `option "sidecar-containers" is cluster-only`)
			})
		}
	}
}
