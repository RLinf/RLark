package universalpod

import (
	"encoding/json"
	"fmt"

	"github.com/rlinf/rlark/api/config"
	corev1 "k8s.io/api/core/v1"
	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"sigs.k8s.io/yaml"
)

// TemplateDefaults uses the shipped CRD schema, not Kubernetes runtime policy.
// Comparing defaulted copies prevents API defaulting from causing write loops.
type TemplateDefaults struct{ schema *structuralschema.Structural }

func NewTemplateDefaults() (*TemplateDefaults, error) {
	data, err := config.CRDFiles.ReadFile("crd/bases/rlinf.io_universalpods.yaml")
	if err != nil {
		return nil, fmt.Errorf("read UniversalPod schema: %w", err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	if err := yaml.Unmarshal(data, &crd); err != nil {
		return nil, fmt.Errorf("decode UniversalPod schema: %w", err)
	}
	for _, version := range crd.Spec.Versions {
		if version.Name != "v1alpha1" || version.Schema == nil || version.Schema.OpenAPIV3Schema == nil {
			continue
		}
		var internal apiextensions.JSONSchemaProps
		if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(version.Schema.OpenAPIV3Schema, &internal, nil); err != nil {
			return nil, err
		}
		root, err := structuralschema.NewStructural(&internal)
		if err != nil {
			return nil, err
		}
		spec := root.Properties["spec"]
		template, ok := spec.Properties["template"]
		if !ok {
			return nil, fmt.Errorf("UniversalPod schema has no template")
		}
		return &TemplateDefaults{schema: &template}, nil
	}
	return nil, fmt.Errorf("UniversalPod v1alpha1 schema is missing")
}

func (d *TemplateDefaults) Apply(template corev1.PodTemplateSpec) (corev1.PodTemplateSpec, error) {
	if d == nil || d.schema == nil {
		return corev1.PodTemplateSpec{}, fmt.Errorf("UniversalPod template defaults are required")
	}
	data, err := json.Marshal(template)
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		return corev1.PodTemplateSpec{}, err
	}
	defaulting.Default(value, d.schema)
	data, err = json.Marshal(value)
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}
	var result corev1.PodTemplateSpec
	if err := json.Unmarshal(data, &result); err != nil {
		return corev1.PodTemplateSpec{}, err
	}
	return result, nil
}
