package v1alpha1

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// IsReservedNodeLabel reports keys that the nodeLabels contract cannot own.
// Native and RLark membership/identity labels remain under their existing owners.
func IsReservedNodeLabel(key string) bool {
	prefix, _, qualified := strings.Cut(key, "/")
	if !qualified {
		return false
	}
	for _, domain := range []string{"rlark.io", "kubernetes.io", "k8s.io"} {
		if prefix == domain || strings.HasSuffix(prefix, "."+domain) {
			return true
		}
	}
	return false
}

// ValidateNodeLabels validates desired labels before any backend effects.
func ValidateNodeLabels(labels map[string]string) error {
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if errs := validation.IsQualifiedName(key); len(errs) != 0 {
			return fmt.Errorf("invalid nodeLabels key %q: %s", key, strings.Join(errs, "; "))
		}
		if IsReservedNodeLabel(key) {
			return fmt.Errorf("reserved nodeLabels key %q", key)
		}
		if errs := validation.IsValidLabelValue(labels[key]); len(errs) != 0 {
			return fmt.Errorf("invalid nodeLabels value for %q: %s", key, strings.Join(errs, "; "))
		}
	}
	return nil
}

// NodeLabelsRevision identifies a canonical desired map, independent of order
// and unrelated Spec changes. Nil and empty both represent no desired labels.
func NodeLabelsRevision(labels map[string]string) string {
	if labels == nil {
		labels = map[string]string{}
	}
	data, _ := json.Marshal(labels) // string maps are always JSON-serializable.
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
