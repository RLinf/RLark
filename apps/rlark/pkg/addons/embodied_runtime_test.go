package addons

import (
	"bytes"
	"io"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/rlinf/rlark/apps/embodied-runtime/charts"
	"go.yaml.in/yaml/v3"
)

func chartObjects(t *testing.T, manifests []Manifest) map[string]map[string]any {
	t.Helper()
	objects := map[string]map[string]any{}
	for _, manifest := range manifests {
		decoder := yaml.NewDecoder(bytes.NewReader(manifest.Raw))
		for {
			var object map[string]any
			if err := decoder.Decode(&object); err != nil {
				if err == io.EOF {
					break
				}
				t.Fatal(err)
			}
			if len(object) == 0 {
				continue
			}
			objects[object["kind"].(string)+"/"+object["metadata"].(map[string]any)["name"].(string)] = object
		}
	}
	return objects
}

func TestEmbodiedAddonSharedChart(t *testing.T) {
	addon, ok := Registry.Get("embodied-runtime-device-plugin")
	if !ok {
		t.Fatal("missing addon")
	}
	for _, parameter := range addon.Meta().Parameters {
		if parameter.Name == "deviceSetup" {
			t.Fatal("redundant setup parameter")
		}
		if parameter.Name == "hostMacvlans" && parameter.DisplayName != "宿主 macvlan 配置" {
			t.Fatal(parameter.DisplayName)
		}
	}
	defaults, err := addon.Render(nil, "rlark-system", "addon", "uid")
	if err != nil {
		t.Fatal(err)
	}
	chartDefaults, err := renderHelmChart(charts.EmbodiedRuntime(), nil, "embodied-runtime", "rlark-system")
	if err != nil || !reflect.DeepEqual(chartObjects(t, defaults), chartObjects(t, chartDefaults)) {
		t.Fatalf("addon defaults differ from chart defaults: %v", err)
	}
	empty := map[string]string{}
	for _, p := range addon.Meta().Parameters {
		empty[p.Name] = ""
	}
	fromUI, err := addon.Render(empty, "rlark-system", "addon", "uid")
	if err != nil || !reflect.DeepEqual(defaults, fromUI) {
		t.Fatalf("empty UI parameters override chart defaults: %v", err)
	}
	for _, tc := range []struct {
		name                        string
		values                      map[string]string
		network, overrides, webhook bool
	}{
		{"default", nil, false, false, false},
		{"global", map[string]string{"hostMacvlans": "- host_nic: eno1\n  name: device0\n  ip: 172.16.0.0/24"}, true, false, false},
		{"node-network", map[string]string{"nodeOverrides": "node-a:\n  model: franka\n  host_macvlans:\n    - name: camera0\n      host_nic: eno1\n      ip: 172.16.0.0/24\nnode-b:\n  model: franka\n  host_macvlans: []"}, true, true, false},
		{"node-no-network", map[string]string{"nodeOverrides": "node-a:\n  host_macvlans: []\n  robots: []"}, false, true, false},
		{"webhook-enabled", map[string]string{"webhookEnabled": "true", "hostMacvlans": "- host_nic: eno1\n  name: device0\n  ip: 172.16.0.0/24"}, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifests, err := addon.Render(tc.values, "rlark-system", "addon", "uid")
			if err != nil {
				t.Fatal(err)
			}
			objects := chartObjects(t, manifests)
			ds := objects["DaemonSet/embodied-runtime-device-plugin"]["spec"].(map[string]any)
			if !reflect.DeepEqual(ds["selector"], map[string]any{"matchLabels": map[string]any{"app": "embodied-runtime-device-plugin"}}) {
				t.Fatal("immutable selector changed")
			}
			pod := ds["template"].(map[string]any)["spec"].(map[string]any)
			hostPID, _ := pod["hostPID"].(bool)
			if hostPID != tc.network {
				t.Fatalf("hostPID=%v", hostPID)
			}
			_, webhook := objects["MutatingWebhookConfiguration/embodied-runtime-device-plugin-webhook"]
			_, secret := objects["Secret/embodied-runtime-device-plugin-webhook-ca"]
			if webhook != tc.webhook || secret {
				t.Fatalf("webhook=%v pre-created CA=%v", webhook, secret)
			}
			_, init := pod["initContainers"]
			if init != tc.overrides {
				t.Fatalf("config renderer=%v", init)
			}
			if tc.overrides {
				renderer := pod["initContainers"].([]any)[0].(map[string]any)
				if _, exists := renderer["readinessProbe"]; exists {
					t.Fatal("regular init must not have readiness probe")
				}
				if renderer["volumeMounts"].([]any)[0].(map[string]any)["name"] != "device-plugin-config" {
					t.Fatal("renderer must mount the template")
				}
			}
			var config map[string]any
			cm := objects["ConfigMap/embodied-runtime-device-plugin-config"]["data"].(map[string]any)
			if err := yaml.Unmarshal([]byte(cm["device-plugin.yaml"].(string)), &config); err != nil {
				t.Fatal(err)
			}
			if config["model"] != "" || config["camera"].(map[string]any)["manager_mode"] != "disabled" || config["ros"].(map[string]any)["manager_mode"] != "disabled" {
				t.Fatal("chart controller defaults changed")
			}
			for _, name := range []string{"camera-controller-headless", "ros-controller-headless"} {
				if objects["Service/"+name] != nil {
					t.Fatal("disabled controller has Service " + name)
				}
			}
			plugin := pod["containers"].([]any)[0].(map[string]any)
			if _, exists := plugin["readinessProbe"]; exists {
				t.Fatal("webhook readiness must not block nodes without local host_macvlans")
			}
			mounted := false
			for _, mount := range plugin["volumeMounts"].([]any) {
				if mount.(map[string]any)["mountPath"] == "/opt/rlinf/bin" {
					mounted = true
				}
			}
			if !mounted {
				t.Fatal("missing device binary directory")
			}
			if tc.webhook {
				args := plugin["args"].([]any)
				if !slices.Contains(args, any("--webhook")) || !slices.Contains(args, any("--webhook-addr=:9443")) {
					t.Fatal("all plugin Pods must receive webhook flags")
				}
				service := objects["Service/embodied-runtime-device-plugin-webhook"]["spec"].(map[string]any)
				labels := ds["template"].(map[string]any)["metadata"].(map[string]any)["labels"].(map[string]any)
				for key, value := range service["selector"].(map[string]any) {
					if labels[key] != value {
						t.Fatalf("webhook Service selector %s=%v does not select plugin Pods", key, value)
					}
				}
				wh := objects["MutatingWebhookConfiguration/embodied-runtime-device-plugin-webhook"]["webhooks"].([]any)[0].(map[string]any)
				if _, exists := wh["clientConfig"].(map[string]any)["caBundle"]; exists {
					t.Fatal("chart must not own runtime caBundle")
				}
				operations := wh["rules"].([]any)[0].(map[string]any)["operations"]
				if !reflect.DeepEqual(operations, []any{"CREATE", "UPDATE"}) {
					t.Fatal("webhook admission rules must retain the existing operations")
				}
			}
		})
	}
}

func TestEmbodiedAddonRejectsMalformedValues(t *testing.T) {
	addon, _ := Registry.Get("embodied-runtime-device-plugin")
	for _, values := range []map[string]string{
		{"deviceCount": "1.5"}, {"deviceCount": "-1"}, {"nodeSelector": "no-equals"}, {"robots": "not-a-list"},
		{"hostMacvlans": "- host_nicc: eno1"}, {"hostMacvlans": "[]\n---\n[]"},
		{"nodeOverrides": "node-a: []"}, {"nodeOverrides": "node-a:\n  host_macvlans: wrong"},
		{"nodeOverrides": "node-a:\n  host_macvlans:\n  - host_nicc: eno1"},
	} {
		if _, err := addon.Render(values, "rlark-system", "addon", "uid"); err == nil {
			t.Fatalf("accepted %v", values)
		}
	}
}

func TestEmbeddedChartMatchesHelmCLI(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm CLI unavailable")
	}
	values := map[string]any{"webhook": map[string]any{"enabled": true}, "nodeOverrides": map[string]any{"node-a": map[string]any{"host_macvlans": []any{map[string]any{"host_nic": "eno1", "name": "device0", "ip": "172.16.0.0/24"}}}}}
	manifests, err := renderHelmChart(charts.EmbodiedRuntime(), values, "embodied-runtime", "rlark-system")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := yaml.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("helm", "template", "embodied-runtime", filepath.Join("..", "..", "..", "embodied-runtime", "charts", "embodied-runtime"), "--namespace", "rlark-system", "-f", "-")
	command.Stdin = bytes.NewReader(encoded)
	raw, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, raw)
	}
	if !reflect.DeepEqual(chartObjects(t, manifests), chartObjects(t, []Manifest{{Raw: raw}})) {
		t.Fatal("embedded render differs from Helm CLI")
	}
}

func TestEmbodiedNodeShorthandIsHandledByChart(t *testing.T) {
	addon, _ := Registry.Get("embodied-runtime-device-plugin")
	manifests, err := addon.Render(map[string]string{"nodeOverrides": "node-a:\n  robots:\n  - name: legacy\n    ip: 172.16.0.2\n  macvlans: []\n  ros:\n    http_addr: :8081"}, "rlark-system", "addon", "uid")
	if err != nil {
		t.Fatal(err)
	}
	objects := chartObjects(t, manifests)
	data := objects["ConfigMap/embodied-runtime-device-plugin-config"]["data"].(map[string]any)
	var overrides map[string]any
	if err := yaml.Unmarshal([]byte(data["node-overrides.yaml"].(string)), &overrides); err != nil {
		t.Fatal(err)
	}
	node := overrides["node-a"].(map[string]any)
	if _, exists := node["robots"]; exists {
		t.Fatal("shorthand not normalized by chart")
	}
	ros := node["ros"].(map[string]any)
	if ros["http_addr"] != ":8081" || ros["robots"].([]any)[0].(map[string]any)["name"] != "legacy" {
		t.Fatal(ros)
	}
}

func TestEmbodiedAddonOptionalControllers(t *testing.T) {
	addon, _ := Registry.Get("embodied-runtime-device-plugin")
	for _, controller := range []string{"ros", "camera", "ros2"} {
		t.Run(controller, func(t *testing.T) {
			for _, enabled := range []string{"true", "false", ""} {
				parameters := map[string]string{
					"chartValues": "config:\n  " + controller + ":\n    enabled: true\n    pod:\n      image: example/controller:advanced",
				}
				if enabled != "" {
					parameters[controller+"Enabled"] = enabled
				}
				manifests, err := addon.Render(parameters, "rlark-system", "addon", "uid")
				if err != nil {
					t.Fatal(err)
				}
				objects := chartObjects(t, manifests)
				var config map[string]any
				data := objects["ConfigMap/embodied-runtime-device-plugin-config"]["data"].(map[string]any)
				if err := yaml.Unmarshal([]byte(data["device-plugin.yaml"].(string)), &config); err != nil {
					t.Fatal(err)
				}
				section := config[controller].(map[string]any)
				if enabled == "true" {
					if section["manager_mode"] != "pod" || section["pod"].(map[string]any)["image"] != "example/controller:advanced" || objects["Service/"+controller+"-controller-headless"] == nil {
						t.Fatal("controller not enabled", section)
					}
				} else if section["manager_mode"] != "disabled" || section["pod"] != nil || objects["Service/"+controller+"-controller-headless"] != nil {
					t.Fatal("explicit or default false did not disable controller", section)
				}
			}
		})
	}
}

func TestEmbodiedAddonAdvancedConfiguration(t *testing.T) {
	addon, _ := Registry.Get("embodied-runtime-device-plugin")
	parameters := map[string]string{
		"chartValues": `namespace: outside
config:
  model: franka
  hostDevices:
    - host_path: /dev/video0
  ros:
    enabled: true
    types:
      - type: franka
        modes: {}
    pod:
      image: example/ros:advanced
webhook:
  enabled: true
`,
		"rosEnabled": "true", "cameraEnabled": "false", "ros2Enabled": "false", "webhookEnabled": "true",
		"rosImage": "example/ros:parameter", "robots": "- name: robot\n  ip: 192.168.1.100",
		"hostMacvlans": "- name: device0\n  host_nic: eno1\n  ip: 172.16.0.0/24",
	}
	manifests, err := addon.Render(parameters, "rlark-system", "addon", "uid")
	if err != nil {
		t.Fatal(err)
	}
	objects := chartObjects(t, manifests)
	cm := objects["ConfigMap/embodied-runtime-device-plugin-config"]
	if cm["metadata"].(map[string]any)["namespace"] != "rlark-system" {
		t.Fatal("advanced values changed managed namespace")
	}
	var config map[string]any
	if err := yaml.Unmarshal([]byte(cm["data"].(map[string]any)["device-plugin.yaml"].(string)), &config); err != nil {
		t.Fatal(err)
	}
	if config["model"] != "franka" || config["host_devices"].([]any)[0].(map[string]any)["host_path"] != "/dev/video0" {
		t.Fatal("advanced model/hostDevices ignored", config)
	}
	ros := config["ros"].(map[string]any)
	if ros["manager_mode"] != "pod" || ros["pod"].(map[string]any)["image"] != "example/ros:parameter" || ros["types"].([]any)[0].(map[string]any)["type"] != "franka" || ros["robots"].([]any)[0].(map[string]any)["name"] != "robot" {
		t.Fatal("advanced values and parameters were not merged", ros)
	}
	if objects["MutatingWebhookConfiguration/embodied-runtime-device-plugin-webhook"] == nil {
		t.Fatal("explicit webhook switch did not enable webhook")
	}
	parameters["webhookEnabled"] = "false"
	manifests, err = addon.Render(parameters, "rlark-system", "addon", "uid")
	if err != nil || chartObjects(t, manifests)["MutatingWebhookConfiguration/embodied-runtime-device-plugin-webhook"] != nil {
		t.Fatalf("explicit false did not override advanced webhook setting: %v", err)
	}
	delete(parameters, "webhookEnabled")
	manifests, err = addon.Render(parameters, "rlark-system", "addon", "uid")
	if err != nil || chartObjects(t, manifests)["MutatingWebhookConfiguration/embodied-runtime-device-plugin-webhook"] != nil {
		t.Fatalf("default false did not override advanced webhook setting: %v", err)
	}
	for _, values := range []map[string]string{{"webhookEnabled": "true"}, {"webhookEnabled": "false", "hostMacvlans": parameters["hostMacvlans"]}} {
		manifests, err := addon.Render(values, "rlark-system", "addon", "uid")
		if err != nil || chartObjects(t, manifests)["MutatingWebhookConfiguration/embodied-runtime-device-plugin-webhook"] != nil {
			t.Fatalf("webhook requires both enabled and host macvlans: %v", err)
		}
	}
}
