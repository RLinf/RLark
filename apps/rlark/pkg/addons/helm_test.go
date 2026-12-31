package addons

import (
	"encoding/json"
	"reflect"
	"testing"
	"testing/fstest"
)

func TestHelmParameterTypes(t *testing.T) {
	for _, tc := range []struct {
		kind, input string
		want        any
	}{
		{"string", "001", "001"}, {"string", "true", "true"},
		{"int", "2", 2}, {"bool", "false", false},
		{"yaml", "[one, two]", []any{"one", "two"}},
		{"selector", "example.com/pool=robot", map[string]any{"example.com/pool": "robot"}},
	} {
		got, err := parseParameter(tc.kind, tc.input)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s %q: %v, %v", tc.kind, tc.input, got, err)
		}
	}
	for _, tc := range [][2]string{{"int", "1.5"}, {"bool", "yes"}, {"yaml", "{}\n---\n{}"}, {"yaml", "key: a\nkey: b"}, {"selector", "missing-equals"}, {"selector", "bad key=value"}, {"unknown", "value"}} {
		if _, err := parseParameter(tc[0], tc[1]); err == nil {
			t.Fatalf("accepted %v", tc)
		}
	}
}

func TestHelmValuesPaths(t *testing.T) {
	values := map[string]any{"items": []any{map[string]any{"name": "original"}}, "scalar": "value"}
	for path, value := range map[string]any{"nested.image": "image:v1", "items.0.name": "replacement"} {
		if err := setValuePath(values, path, value); err != nil {
			t.Fatal(err)
		}
	}
	if values["items"].([]any)[0].(map[string]any)["name"] != "replacement" {
		t.Fatal("list path not updated")
	}
	for _, path := range []string{"", "nested..key", "scalar.key", "items.2.name", "items.bad.name"} {
		if err := setValuePath(values, path, "value"); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
}

func TestHelmRendererUsesArbitraryChart(t *testing.T) {
	// No Embodied Runtime fields or names: this chart uses the same renderer.
	assets := fstest.MapFS{
		"Chart.yaml":             {Data: []byte("apiVersion: v2\nname: sample\nversion: 0.1.0\n")},
		"values.yaml":            {Data: []byte("service:\n  port: 80\n  enabled: true\nimage: default\nchartOnly: retained\noptional: retained\nitems:\n  - key: default\n")},
		"values.schema.json":     {Data: []byte(`{"type":"object","properties":{"extra":{"type":"object"}}}`)},
		"templates/z.yaml":       {Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: last\n")},
		"templates/NOTES.txt":    {Data: []byte("not a Kubernetes manifest")},
		"templates/_helpers.tpl": {Data: []byte(`{{- define "sample.name" -}}{{ .Release.Name }}{{- end -}}`)},
		"templates/config.yaml": {Data: []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ include "sample.name" . }}
  namespace: {{ .Release.Namespace }}
data:
  values: {{ .Values | toJson | quote }}
`)},
	}
	addon := &helmAddon{
		assets: assets,
		meta: AddonMeta{Renderer: &rendererConfig{Type: "helm", NamespacePath: "targetNamespace"}, Parameters: []AddonParameter{
			{Name: "port", ValueType: "int", ValuesPaths: []string{"service.port"}, Default: "8080"},
			{Name: "enabled", ValueType: "bool", ValuesPaths: []string{"service.enabled"}, Default: "false"},
			{Name: "image", ValueType: "string", ValuesPaths: []string{"image", "nested.image"}, Required: true, Default: "001"},
			{Name: "item", ValueType: "string", ValuesPaths: []string{"items.0.key"}, Default: "updated"},
			{Name: "extra", ValueType: "yaml", ValuesPaths: []string{"extra"}},
			{Name: "optional", ValueType: "string", ValuesPaths: []string{"optional"}},
		}},
	}
	var previous []Manifest
	for i := 0; i < 2; i++ {
		manifests, err := addon.Render(map[string]string{"extra": "{labels: [one, two]}"}, "test-namespace", "test-release", "uid")
		if err != nil {
			t.Fatal(err)
		}
		if len(manifests) != 2 || (previous != nil && !reflect.DeepEqual(previous, manifests)) {
			t.Fatal("rendering must be stable and omit NOTES")
		}
		previous = manifests
		objects := chartObjects(t, manifests)
		object := objects["ConfigMap/test-release"]
		if object == nil || object["metadata"].(map[string]any)["namespace"] != "test-namespace" {
			t.Fatal("incorrect release context")
		}
		var values map[string]any
		if err := json.Unmarshal([]byte(object["data"].(map[string]any)["values"].(string)), &values); err != nil {
			t.Fatal(err)
		}
		if values["optional"] != "retained" || values["chartOnly"] != "retained" {
			t.Fatal("structured defaults lost", values)
		}
		if values["image"] != "001" || values["service"].(map[string]any)["port"] != float64(8080) || values["service"].(map[string]any)["enabled"] != false {
			t.Fatal(values)
		}
		if values["targetNamespace"] != "test-namespace" || values["nested"].(map[string]any)["image"] != "001" || values["items"].([]any)[0].(map[string]any)["key"] != "updated" {
			t.Fatal(values)
		}
	}
	if _, err := addon.Render(map[string]string{"image": ""}, "ns", "release", "uid"); err == nil {
		t.Fatal("accepted empty required parameter")
	}
	if _, err := addon.Render(map[string]string{"extra": "[]"}, "ns", "release", "uid"); err == nil {
		t.Fatal("chart schema was not validated")
	}
	addon.meta.Renderer.ReleaseName = "fixed-release"
	manifests, err := addon.Render(nil, "ns", "ignored-release", "uid")
	if err != nil || chartObjects(t, manifests)["ConfigMap/fixed-release"] == nil {
		t.Fatalf("fixed release not used: %v", err)
	}
	assets["values.yaml"] = &fstest.MapFile{Data: []byte("not-a-mapping")}
	if _, err := addon.Render(nil, "ns", "release", "uid"); err == nil {
		t.Fatal("accepted scalar defaults")
	}
}

func TestHelmMetadataKeepsUIContract(t *testing.T) {
	addon, ok := Registry.Get("embodied-runtime-device-plugin")
	if !ok {
		t.Fatal("catalog entry missing")
	}
	if _, ok := addon.(*helmAddon); !ok {
		t.Fatal("renderer declaration not honored")
	}
	data, err := json.Marshal(addon.Meta())
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	if _, ok := meta["renderer"]; ok {
		t.Fatal("internal renderer exposed to UI")
	}
	for _, p := range meta["parameters"].([]any) {
		parameter := p.(map[string]any)
		for _, field := range []string{"valueType", "valuesPaths"} {
			if _, ok := parameter[field]; ok {
				t.Fatal("internal mapping exposed to UI")
			}
		}
		if parameter["name"] == "deviceCount" && parameter["type"] != "string" {
			t.Fatal("UI type changed")
		}
	}
	legacy, ok := Registry.Get("csi-driver-rclone")
	if !ok {
		t.Fatal("legacy entry missing")
	}
	if _, ok := legacy.(*embeddedAddon); !ok {
		t.Fatal("legacy rendering path changed")
	}
}

func TestHelmAdvancedValues(t *testing.T) {
	assets := fstest.MapFS{
		"Chart.yaml":         {Data: []byte("apiVersion: v2\nname: sample\nversion: 0.1.0\n")},
		"values.yaml":        {Data: []byte("service:\n  port: 80\n  enabled: false\nitems:\n  - key: default\nretained: default\n")},
		"values.schema.json": {Data: []byte(`{"type":"object","properties":{"service":{"type":"object"}}}`)},
		"templates/config.yaml": {Data: []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: sample
data:
  values: {{ .Values | toJson | quote }}
`)},
	}
	addon := &helmAddon{assets: assets, meta: AddonMeta{
		Renderer: &rendererConfig{Type: "helm", NamespacePath: "namespace", ValuesParameter: "advanced"},
		Parameters: []AddonParameter{
			{Name: "enabled", ValueType: "bool", ValuesPaths: []string{"service.enabled"}},
			{Name: "item", ValuesPaths: []string{"items.0.key"}},
			{Name: "advanced", ValueType: "yaml"},
		},
	}}
	render := func(parameters map[string]string) map[string]any {
		t.Helper()
		manifests, err := addon.Render(parameters, "managed", "release", "uid")
		if err != nil {
			t.Fatal(err)
		}
		var values map[string]any
		if err := json.Unmarshal([]byte(chartObjects(t, manifests)["ConfigMap/sample"]["data"].(map[string]any)["values"].(string)), &values); err != nil {
			t.Fatal(err)
		}
		return values
	}
	advanced := "namespace: outside\nservice:\n  enabled: true\nitems:\n  - key: advanced\n  - key: second\nretained: null"
	for i := 0; i < 2; i++ {
		values := render(map[string]string{"advanced": advanced, "enabled": ""})
		service := values["service"].(map[string]any)
		if service["enabled"] != true || service["port"] != float64(80) || values["namespace"] != "managed" {
			t.Fatal("advanced values did not preserve defaults/namespace", values)
		}
		if len(values["items"].([]any)) != 2 || values["items"].([]any)[0].(map[string]any)["key"] != "advanced" {
			t.Fatal("advanced list was not replaced", values)
		}
		if _, ok := values["retained"]; ok {
			t.Fatal("explicit null must remove chart default", values)
		}
		values = render(map[string]string{"advanced": advanced, "enabled": "false", "item": "parameter"})
		if values["service"].(map[string]any)["enabled"] != false || values["items"].([]any)[0].(map[string]any)["key"] != "parameter" {
			t.Fatal("independent parameters must take precedence", values)
		}
	}
	if values := render(nil); values["retained"] != "default" || values["service"].(map[string]any)["enabled"] != false {
		t.Fatal("render polluted chart defaults", values)
	}
	for _, value := range []string{"[]", "scalar", "null", "a: [", "a: 1\na: 2", "{}\n---\n{}", "service: []"} {
		if _, err := addon.Render(map[string]string{"advanced": value}, "ns", "release", "uid"); err == nil {
			t.Fatalf("accepted invalid advanced values %q", value)
		}
	}
}
