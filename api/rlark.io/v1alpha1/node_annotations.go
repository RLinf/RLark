package v1alpha1

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// NodeAnnotationsBudget bounds the JSON-encoded desired annotation map on write
// paths, not in the CRD schema. It leaves room for ownership and protocol data.
const NodeAnnotationsBudget = 32 << 10

// ValidateNodeAnnotations validates backend intent, not observed native metadata.
// Annotation values may contain spaces, newlines and arbitrary structured text.
func ValidateNodeAnnotations(annotations map[string]string) error {
	keys := make([]string, 0, len(annotations))
	for key := range annotations {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if errs := validation.IsQualifiedName(key); len(errs) != 0 {
			return fmt.Errorf("invalid nodeAnnotations key %q: %s", key, strings.Join(errs, "; "))
		}
		if IsReservedNodeLabel(key) {
			return fmt.Errorf("reserved nodeAnnotations key %q", key)
		}
	}
	data, _ := json.Marshal(annotations)
	if len(data) > NodeAnnotationsBudget {
		return fmt.Errorf("nodeAnnotations exceeds %d JSON bytes", NodeAnnotationsBudget)
	}
	return nil
}

// NodeAnnotationsRevision identifies a canonical map; nil and empty are equal.
func NodeAnnotationsRevision(annotations map[string]string) string {
	return NodeLabelsRevision(annotations)
}
