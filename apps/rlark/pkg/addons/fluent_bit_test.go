package addons

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestFluentBitWorkloadLogs(t *testing.T) {
	addon, ok := Registry.Get("fluent-bit")
	if !ok {
		t.Fatal("missing Fluent Bit addon")
	}
	manifests, err := addon.Render(map[string]string{
		"endpoint": "logs.example.com:10011", "clusterId": "test-cluster", "logstore": "logs",
	}, "rlark-system", "fluent-bit", "test-uid")
	if err != nil {
		t.Fatal(err)
	}
	var config, script string
	for _, manifest := range manifests {
		var obj struct {
			Kind string            `yaml:"kind"`
			Data map[string]string `yaml:"data"`
		}
		if err := yaml.Unmarshal(manifest.Raw, &obj); err != nil {
			t.Fatal(err)
		}
		if obj.Kind == "ConfigMap" {
			config, script = obj.Data["fluent-bit.conf"], obj.Data["metadata.lua"]
		}
	}
	for _, want := range []string{"*_ns-default_*.log", "*_ns-te-*_*.log", "*_rlark-system_*.log", "/fluent-bit/etc/metadata.lua"} {
		if !strings.Contains(config, want) {
			t.Fatalf("missing collector configuration %q", want)
		}
	}
	if strings.Contains(config, "Name    stdout") || !strings.Contains(script, "rlark.io/management-job-name") || !strings.Contains(script, "rlark.io/tenant-id") {
		t.Fatal("collector must attribute Job logs without echoing workloads to stdout")
	}
	t.Run("filter", func(t *testing.T) {
		lua, err := exec.LookPath("lua")
		if err != nil {
			t.Skip("Lua interpreter unavailable")
		}
		path := filepath.Join(t.TempDir(), "filter.lua")
		const cases = `
local function input(tenant)
  return {log='message', job='input', tenant='input', kubernetes={
    namespace_name='ns-'..tenant, container_name='main', pod_name='actor-0',
    labels={['rlark.io/tenant-id']=tenant,['rlark.io/management-task-uid']='uid'},
    annotations={['rlark.io/management-task-name']='actor',['rlark.io/management-task-uid']='uid',
                 ['rlark.io/management-job-name']='job-a'}}}
end
for _, tenant in ipairs({'default','te-1234567890abcdef'}) do
  local code, _, r = process_k8s('', 0, input(tenant))
  assert(code == 2 and r.job == 'job-a' and r.tenant == tenant and r.task == 'actor')
  assert(r.pod == 'actor-0' and r.container == 'main' and r.content == 'message')
  assert(r.kubernetes == nil and r.cluster_id == 'test-cluster')
end
local r = input('default')
r.kubernetes.namespace_name = 'ns-te-1234567890abcdef'
assert(process_k8s('', 0, r) == -1)
r = input('default')
r.kubernetes.annotations['rlark.io/management-job-name'] = nil
assert(process_k8s('', 0, r) == -1)
r = input('default')
r.kubernetes.labels['rlark.io/management-task-uid'] = 'different'
assert(process_k8s('', 0, r) == -1)
assert(process_k8s('', 0, {}) == -1)
assert(process_k8s('', 0, input('te-other')) == -1)
r = input('default')
r.kubernetes.namespace_name = 'rlark-system'
local code, _, out = process_k8s('', 0, r)
assert(code == 2 and not out.job and not out.tenant)
`
		if err := os.WriteFile(path, []byte(script+cases), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(lua, path).CombinedOutput(); err != nil {
			t.Fatalf("Lua filter: %v: %s", err, out)
		}
	})
}
