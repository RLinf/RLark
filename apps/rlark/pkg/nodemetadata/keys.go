// Package nodemetadata defines the key boundaries of the existing Node metadata,
// desired backend maps and observed backend maps. It performs no I/O.
package nodemetadata

import (
	"fmt"
	"strings"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

const (
	// Enabled is the native Kubernetes enrollment switch and management query projection.
	Enabled = "rlark.io/enabled"
	// Unschedulable is the native projection of Node.spec.unschedulable.
	Unschedulable = "rlark.io/unschedulable"
	// StaleSince belongs to Node discovery and cleanup, not administrator descriptions.
	StaleSince = "rlark.io/stale-since"
	// SkipSync controls persistence by presence, regardless of its string value.
	SkipSync = "skip-sync"
	// LabelsOwner is the private native backend label ownership record.
	LabelsOwner = "rlark.io/node-labels-owner"
	// AnnotationsOwner is the independent private native annotation ownership record.
	AnnotationsOwner = "rlark.io/node-annotations-owner"
)

// IsDescription identifies the finite management annotation keys. Model and the
// enum category remain accepted legacy inputs, not new independent attributes.
func IsDescription(key string) bool {
	switch key {
	case "rlark.io/city", "rlark.io/region", "rlark.io/gpu-model", "rlark.io/device-model", "rlark.io/model",
		v1alpha1.LabelNodeCategory, v1alpha1.LabelNodeCategory + "-cloud", v1alpha1.LabelNodeCategory + "-edge", v1alpha1.LabelNodeCategory + "-robot":
		return true
	default:
		return false
	}
}

// DiscoveryLabels returns only the two discovery-owned management indexes.
// Identity indexes and descriptions must never be copied from native labels.
func DiscoveryLabels(native map[string]string, agentType string) map[string]string {
	result := map[string]string{v1alpha1.LabelAgentType: agentType}
	if value, exists := native[Enabled]; exists {
		result[Enabled] = value
	}
	return result
}

// MergeDiscoveryLabels replaces discovery-owned keys only. Unclassified legacy
// metadata is retained; a missing projection does not retain a stale value.
func MergeDiscoveryLabels(current, discovery map[string]string) map[string]string {
	result := make(map[string]string, len(current)+2)
	for key, value := range current {
		result[key] = value
	}
	for _, key := range []string{Enabled, v1alpha1.LabelAgentType} {
		delete(result, key)
		if value, exists := discovery[key]; exists {
			result[key] = value
		}
	}
	return result
}

// ValidateManagementChange rejects changes to system metadata, including removal
// through whole-map replacement. Unchanged legacy keys are tolerated. Tenant and
// creator are stamped separately by authenticated creation paths.
func ValidateManagementChange(oldLabels, newLabels, oldAnnotations, newAnnotations map[string]string) error {
	for _, pair := range []struct {
		old, next   map[string]string
		annotations bool
	}{{oldLabels, newLabels, false}, {oldAnnotations, newAnnotations, true}} {
		keys := make(map[string]struct{}, len(pair.old)+len(pair.next))
		for key := range pair.old {
			keys[key] = struct{}{}
		}
		for key := range pair.next {
			keys[key] = struct{}{}
		}
		for key := range keys {
			oldValue, oldExists := pair.old[key]
			newValue, newExists := pair.next[key]
			if oldExists == newExists && oldValue == newValue {
				continue
			}
			if pair.annotations && IsDescription(key) {
				if newExists && strings.HasPrefix(key, v1alpha1.LabelNodeCategory+"-") && newValue != "true" && newValue != "false" {
					return fmt.Errorf("classification annotation %q must be true or false", key)
				}
				if newExists && key == v1alpha1.LabelNodeCategory && newValue != "" {
					for _, value := range strings.Split(newValue, ",") {
						switch strings.TrimSpace(value) {
						case "cloud", "edge", "robot":
						default:
							return fmt.Errorf("unsupported node category %q", value)
						}
					}
				}
				continue
			}
			if !protectedKey(key) {
				continue
			}
			return fmt.Errorf("management metadata key %q is maintained by a system workflow", key)
		}
	}
	return nil
}

func protectedKey(key string) bool {
	return key == SkipSync || key == tenant.IDLabel || key == tenant.CreatedByAnnotation || reservedDomain(key)
}

func reservedDomain(key string) bool {
	domain, _, qualified := strings.Cut(key, "/")
	if !qualified {
		return false
	}
	for _, reserved := range []string{"rlark.io", "kubernetes.io", "k8s.io"} {
		if domain == reserved || strings.HasSuffix(domain, "."+reserved) {
			return true
		}
	}
	return false
}

// ValidateRelayLabels preserves single-edit backend semantics, but rejects
// reserved domains and invalid keys/values for both set and delete operations.
func ValidateRelayLabels(patch map[string]any) error {
	for key, raw := range patch {
		if reservedDomain(key) || key == SkipSync {
			return fmt.Errorf("label %q requires its dedicated system workflow", key)
		}
		value := ""
		if raw != nil {
			var ok bool
			value, ok = raw.(string)
			if !ok {
				return fmt.Errorf("label %q must be a string or null", key)
			}
		}
		if err := v1alpha1.ValidateNodeLabels(map[string]string{key: value}); err != nil {
			return err
		}
	}
	return nil
}

// ValidateRelayAnnotations validates a bounded single-edit annotation patch.
// Null deletes and empty strings are distinct; values retain free-text semantics.
func ValidateRelayAnnotations(patch map[string]any) error {
	values := make(map[string]string, len(patch))
	for key, raw := range patch {
		if reservedDomain(key) || key == SkipSync {
			return fmt.Errorf("annotation %q requires its dedicated system workflow", key)
		}
		value := ""
		if raw != nil {
			var ok bool
			value, ok = raw.(string)
			if !ok {
				return fmt.Errorf("annotation %q must be a string or null", key)
			}
		}
		values[key] = value
	}
	return v1alpha1.ValidateNodeAnnotations(values)
}
