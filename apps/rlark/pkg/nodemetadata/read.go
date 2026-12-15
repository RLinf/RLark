package nodemetadata

import (
	"fmt"
	"slices"
	"strings"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Description reads only registered management descriptions. Presence, including
// an empty value, stops fallback. Unknown keys never gain annotation semantics.
func Description(node *v1alpha1.Node, key string) (string, bool) {
	if !IsDescription(key) {
		return "", false
	}
	for _, values := range []map[string]string{node.Annotations, node.Labels, node.Status.ObservedNodeLabels} {
		if value, exists := values[key]; exists {
			return value, true
		}
	}
	if key == "rlark.io/gpu-model" || key == "rlark.io/device-model" {
		return Description(node, "rlark.io/model")
	}
	return "", false
}

var categoryOrder = []v1alpha1.NodeCategory{v1alpha1.NodeCategoryCloud, v1alpha1.NodeCategoryEdge, v1alpha1.NodeCategoryRobot}

// Categories uses canonical boolean annotations as one complete source. Legacy
// forms are read from the first map with category keys, never unioned across maps.
// Malformed legacy values are surfaced rather than replaced by another source.
func Categories(node *v1alpha1.Node) ([]v1alpha1.NodeCategory, error) {
	for _, c := range categoryOrder {
		if _, exists := node.Annotations[v1alpha1.LabelNodeCategory+"-"+string(c)]; exists {
			return parseCategories(node.Annotations, false)
		}
	}
	for _, source := range []map[string]string{node.Annotations, node.Labels, node.Status.ObservedNodeLabels} {
		if _, exists := source[v1alpha1.LabelNodeCategory]; exists {
			return parseCategories(source, true)
		}
		for _, c := range categoryOrder {
			if _, exists := source[v1alpha1.LabelNodeCategory+"-"+string(c)]; exists {
				return parseCategories(source, true)
			}
		}
	}
	return nil, nil
}

func parseCategories(source map[string]string, legacy bool) ([]v1alpha1.NodeCategory, error) {
	selected := map[v1alpha1.NodeCategory]bool{}
	if raw, exists := source[v1alpha1.LabelNodeCategory]; legacy && exists && raw != "" {
		for _, value := range strings.Split(raw, ",") {
			c := v1alpha1.NodeCategory(strings.TrimSpace(value))
			if !slices.Contains(categoryOrder, c) {
				return nil, fmt.Errorf("invalid node category in %s", v1alpha1.LabelNodeCategory)
			}
			selected[c] = true
		}
	}
	for _, c := range categoryOrder {
		key := v1alpha1.LabelNodeCategory + "-" + string(c)
		if value, exists := source[key]; exists {
			if value != "true" && value != "false" {
				return nil, fmt.Errorf("classification %q must be true or false", key)
			}
			if value == "true" {
				selected[c] = true
			}
		}
	}
	result := make([]v1alpha1.NodeCategory, 0, len(selected))
	for _, c := range categoryOrder {
		if selected[c] {
			result = append(result, c)
		}
	}
	return result, nil
}

// SelectorValues normalizes placement alternatives deterministically. A single
// empty value is meaningful; empty entries in a multi-value set are invalid.
func SelectorValues(raw string) ([]string, error) {
	values := strings.Split(raw, ",")
	for i := range values {
		values[i] = strings.TrimSpace(values[i])
		if len(values) > 1 && values[i] == "" {
			return nil, fmt.Errorf("selector alternatives must not contain empty entries")
		}
	}
	slices.Sort(values)
	return slices.Compact(values), nil
}

// ValidateSelector validates management placement keys without mistaking free
// text descriptions for native label values.
func ValidateSelector(selector map[string]string) error {
	for key, raw := range selector {
		if errors := validation.IsQualifiedName(key); len(errors) != 0 {
			return fmt.Errorf("invalid placement key %q: %s", key, strings.Join(errors, "; "))
		}
		values, err := SelectorValues(raw)
		if err != nil {
			return fmt.Errorf("placement %q: %w", key, err)
		}
		for _, value := range values {
			switch {
			case key == v1alpha1.LabelNodeCategory:
				if !slices.Contains(categoryOrder, v1alpha1.NodeCategory(value)) {
					return fmt.Errorf("unsupported category selector %q", key)
				}
			case strings.HasPrefix(key, v1alpha1.LabelNodeCategory+"-") && IsDescription(key):
				if value != "true" && value != "false" {
					return fmt.Errorf("classification selector %q must be true or false", key)
				}
			case !IsDescription(key):
				if errors := validation.IsValidLabelValue(value); len(errors) != 0 {
					return fmt.Errorf("invalid native selector value for %q", key)
				}
			}
		}
	}
	return nil
}

// MatchesSelector matches registered descriptions by management semantics and
// every other key by observed native labels only. No desired-state fallback.
func MatchesSelector(node *v1alpha1.Node, selector map[string]string) (bool, error) {
	if err := ValidateSelector(selector); err != nil {
		return false, err
	}
	for key, raw := range selector {
		values, _ := SelectorValues(raw) // validated above
		if key == v1alpha1.LabelNodeCategory || (IsDescription(key) && strings.HasPrefix(key, v1alpha1.LabelNodeCategory+"-")) {
			categories, err := Categories(node)
			if err != nil {
				return false, err
			}
			if key == v1alpha1.LabelNodeCategory {
				matched := false
				for _, c := range categories {
					if slices.Contains(values, string(c)) {
						matched = true
					}
				}
				if !matched {
					return false, nil
				}
			} else {
				value := "false"
				if slices.Contains(categories, v1alpha1.NodeCategory(strings.TrimPrefix(key, v1alpha1.LabelNodeCategory+"-"))) {
					value = "true"
				}
				if !slices.Contains(values, value) {
					return false, nil
				}
			}
			continue
		}
		value, exists := node.Status.ObservedNodeLabels[key]
		if IsDescription(key) {
			value, exists = Description(node, key)
		}
		if !exists || !slices.Contains(values, value) {
			return false, nil
		}
	}
	return true, nil
}

// DescriptionChanged compares effective management inputs, not internal markers.
func DescriptionChanged(old, next *v1alpha1.Node) bool {
	for _, key := range []string{"rlark.io/city", "rlark.io/region", "rlark.io/gpu-model", "rlark.io/device-model", "rlark.io/model"} {
		a, ae := Description(old, key)
		b, be := Description(next, key)
		if a != b || ae != be {
			return true
		}
	}
	a, ae := Categories(old)
	b, be := Categories(next)
	return !slices.Equal(a, b) || fmt.Sprint(ae) != fmt.Sprint(be)
}
