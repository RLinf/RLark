package addons

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/rlinf/rlark/apps/embodied-runtime/charts"
	"go.yaml.in/yaml/v3"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"k8s.io/apimachinery/pkg/api/validate/content"
)

// Chart assets are registered once; catalog entries select a chart declaratively.
var chartAssets = map[string]fs.FS{"embodied-runtime": charts.EmbodiedRuntime()}

type rendererConfig struct {
	Type            string `yaml:"type"`
	Chart           string `yaml:"chart"`
	ReleaseName     string `yaml:"releaseName"`
	NamespacePath   string `yaml:"namespacePath"`
	ValuesParameter string `yaml:"valuesParameter"`
}

type helmAddon struct {
	meta   AddonMeta
	assets fs.FS
}

func (a *helmAddon) Meta() AddonMeta { return a.meta }

func decodeValueYAML(value string) (any, error) {
	decoder := yaml.NewDecoder(strings.NewReader(value))
	var result any
	if err := decoder.Decode(&result); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("expected one YAML document")
	}
	return result, nil
}

func parseParameter(kind, value string) (any, error) {
	switch kind {
	case "", "string":
		return value, nil
	case "int":
		return strconv.Atoi(value)
	case "bool":
		return strconv.ParseBool(value)
	case "yaml":
		return decodeValueYAML(value)
	case "selector":
		key, label, ok := strings.Cut(strings.TrimSpace(value), "=")
		if !ok || len(content.IsLabelKey(key)) != 0 || len(content.IsLabelValue(label)) != 0 {
			return nil, fmt.Errorf("expected label=value")
		}
		return map[string]any{key: label}, nil
	default:
		return nil, fmt.Errorf("unsupported value type %q", kind)
	}
}

// setValuePath updates nested maps and existing list items (for example,
// devicePlugin.tolerations.0.key). Lists must be supplied by chart defaults or advanced values.
func setValuePath(values map[string]any, path string, value any) error {
	parts := strings.Split(path, ".")
	var current any = values
	for i, part := range parts {
		if part == "" {
			return fmt.Errorf("empty values path segment")
		}
		last := i == len(parts)-1
		switch node := current.(type) {
		case map[string]any:
			if last {
				node[part] = value
				return nil
			}
			if _, ok := node[part]; !ok {
				node[part] = map[string]any{}
			}
			current = node[part]
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(node) {
				return fmt.Errorf("invalid list index %q", part)
			}
			if last {
				node[index] = value
				return nil
			}
			current = node[index]
		default:
			return fmt.Errorf("values path %q crosses a scalar", path)
		}
	}
	return nil
}

func (a *helmAddon) Render(parameters map[string]string, namespace, addonName, addonUID string) ([]Manifest, error) {
	values := map[string]any{}
	defaults, err := fs.ReadFile(a.assets, "values.yaml")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read chart defaults: %w", err)
	}
	if len(defaults) > 0 {
		decoded, err := decodeValueYAML(string(defaults))
		if err != nil {
			return nil, fmt.Errorf("decode chart defaults: %w", err)
		}
		var ok bool
		values, ok = decoded.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("chart defaults must be a mapping")
		}
	}
	config := a.meta.Renderer
	for _, p := range a.meta.Parameters {
		if p.Name != config.ValuesParameter {
			continue
		}
		value, ok := parameters[p.Name]
		if !ok {
			value = p.Default
		}
		if strings.TrimSpace(value) == "" {
			if p.Required {
				return nil, fmt.Errorf("parameter %s is required", p.Name)
			}
			continue
		}
		decoded, err := decodeValueYAML(value)
		if err != nil {
			return nil, fmt.Errorf("parameter %s: %w", p.Name, err)
		}
		overrides, ok := decoded.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("parameter %s must be a mapping", p.Name)
		}
		values = chartutil.MergeTables(overrides, values)
	}
	for _, p := range a.meta.Parameters {
		if p.Name == config.ValuesParameter {
			continue
		}
		value, ok := parameters[p.Name]
		if !ok {
			value = p.Default
		}
		if strings.TrimSpace(value) == "" {
			if p.Required {
				return nil, fmt.Errorf("parameter %s is required", p.Name)
			}
			continue // Keep the structured chart default for optional empty input.
		}
		parsed, err := parseParameter(p.ValueType, value)
		if err != nil {
			return nil, fmt.Errorf("parameter %s: %w", p.Name, err)
		}
		for _, path := range p.ValuesPaths {
			if err := setValuePath(values, path, parsed); err != nil {
				return nil, fmt.Errorf("parameter %s: %w", p.Name, err)
			}
		}
	}
	if config.NamespacePath != "" {
		if err := setValuePath(values, config.NamespacePath, namespace); err != nil {
			return nil, err
		}
	}
	release := config.ReleaseName
	if release == "" {
		release = addonName
	}
	return renderHelmChart(a.assets, values, release, namespace)
}

// Helm only renders; resource ownership and lifecycle belong to the controller.
func renderHelmChart(assets fs.FS, values map[string]any, release, namespace string) ([]Manifest, error) {
	var files []*loader.BufferedFile
	if err := fs.WalkDir(assets, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(assets, name)
		if err != nil {
			return err
		}
		files = append(files, &loader.BufferedFile{Name: name, Data: data})
		return nil
	}); err != nil {
		return nil, err
	}
	chart, err := loader.LoadFiles(files)
	if err != nil {
		return nil, fmt.Errorf("load chart: %w", err)
	}
	renderValues, err := chartutil.ToRenderValues(chart, values, chartutil.ReleaseOptions{Name: release, Namespace: namespace, Revision: 1, IsInstall: true}, chartutil.DefaultCapabilities)
	if err != nil {
		return nil, fmt.Errorf("build chart values: %w", err)
	}
	rendered, err := engine.Render(chart, renderValues)
	if err != nil {
		return nil, fmt.Errorf("render chart: %w", err)
	}
	var names []string
	for name, raw := range rendered {
		if strings.HasSuffix(name, ".yaml") && strings.TrimSpace(raw) != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	result := make([]Manifest, 0, len(names))
	for _, name := range names {
		result = append(result, Manifest{Raw: []byte(rendered[name])})
	}
	return result, nil
}
