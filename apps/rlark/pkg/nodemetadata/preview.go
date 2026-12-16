package nodemetadata

import (
	"strings"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// SelectorPreview is a detached compatibility diagnostic, not persisted intent
// or a new candidate API. Scope, readiness and Pod constraints are not evaluated.
type SelectorPreview struct {
	Namespace    string `json:"namespace"`
	Name         string `json:"name"`
	LegacyMatch  bool   `json:"legacyMatch"`
	CurrentMatch bool   `json:"currentMatch"`
	Error        string `json:"error,omitempty"`
}

// PreviewSelector compares the historical observed-label/arbitrary-annotation
// matching with canonical per-key matching. It performs no migration or I/O.
func PreviewSelector(nodes []v1alpha1.Node, selector map[string]string) []SelectorPreview {
	result := make([]SelectorPreview, 0, len(nodes))
	for i := range nodes {
		node := &nodes[i]
		legacy := true
		for key, raw := range selector {
			value, exists := node.Status.ObservedNodeLabels[key]
			if !exists {
				value, exists = node.Annotations[key]
			}
			matched := false
			for _, alternative := range strings.Split(raw, ",") {
				if exists && alternative == value {
					matched = true
				}
			}
			if !matched {
				legacy = false
				break
			}
		}
		current, err := MatchesSelector(node, selector)
		row := SelectorPreview{Namespace: node.Namespace, Name: node.Name, LegacyMatch: legacy, CurrentMatch: current}
		if err != nil {
			row.Error = err.Error()
		}
		result = append(result, row)
	}
	return result
}
