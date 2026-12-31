package httpapi

import (
	"testing"

	"go.yaml.in/yaml/v3"
)

// Public service facts belong in the authoritative OpenAPI artifact, not only
// in prose or the generated CRD reference.
func TestSwaggerDocumentsNodeServiceAndManagementFacts(t *testing.T) {
	var document struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Type string   `yaml:"type"`
					Enum []string `yaml:"enum"`
				} `yaml:"properties"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(loadSwaggerData(t), &document); err != nil {
		t.Fatal(err)
	}
	for schema, fields := range map[string][]string{
		"ClusterInfo":           {"managementMode", "accessStatus", "accessReason", "clientId", "healthyServiceNodes", "nodeRuntimeCounts", "nodeServiceOnly", "readyNodes", "connectedNodes"},
		"NodeSpec":              {"runtime", "nodeLabels", "nodeAnnotations"},
		"NodeStatus":            {"conditions", "observedNodeLabels", "nodeLabelsStatus", "observedNodeAnnotations", "nodeAnnotationsStatus", "agentService", "backendObservation", "nodeServiceSessionID"},
		"NodeAnnotationsStatus": {"state", "observedAt", "observedGeneration", "desiredRevision", "appliedRevision", "reason", "message"},
	} {
		for _, field := range fields {
			if _, ok := document.Components.Schemas[schema].Properties[field]; !ok {
				t.Errorf("OpenAPI %s is missing %s", schema, field)
			}
		}
	}
	modes := document.Components.Schemas["ClusterInfo"].Properties["managementMode"].Enum
	if len(modes) != 2 || modes[0] != "ClusterAgent" || modes[1] != "NodeOnly" {
		t.Fatalf("unexpected management modes: %v", modes)
	}
}
