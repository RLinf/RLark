// Package nodeplacement translates placement into native Kubernetes constraints.
// It performs no I/O and never interprets native Pod fields as management data.
package nodeplacement

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/component-helpers/scheduling/corev1/nodeaffinity"
)

// AndRequired conjoins expressions with every original OR branch.
// Each fields group is ANDed internally; different groups are OR branches.
func AndRequired(spec *corev1.PodSpec, expressions []corev1.NodeSelectorRequirement, fields [][]corev1.NodeSelectorRequirement) {
	if len(expressions)+len(fields) == 0 {
		return
	}
	if len(fields) == 0 {
		fields = [][]corev1.NodeSelectorRequirement{nil}
	}
	var terms []corev1.NodeSelectorTerm
	for _, group := range fields {
		terms = append(terms, corev1.NodeSelectorTerm{MatchExpressions: expressions, MatchFields: group})
	}
	if spec.Affinity == nil {
		spec.Affinity = &corev1.Affinity{}
	}
	if spec.Affinity.NodeAffinity == nil {
		spec.Affinity.NodeAffinity = &corev1.NodeAffinity{}
	}
	selector := spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
	if selector == nil {
		selector = &corev1.NodeSelector{NodeSelectorTerms: terms}
		spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = selector.DeepCopy()
		return
	}
	var combined []corev1.NodeSelectorTerm
	for i := range selector.NodeSelectorTerms {
		term := &selector.NodeSelectorTerms[i]
		if len(term.MatchExpressions)+len(term.MatchFields) == 0 {
			continue
		}
		for _, added := range terms {
			merged := added.DeepCopy()
			if len(added.MatchExpressions)+len(added.MatchFields) > 0 {
				merged = term.DeepCopy()
				merged.MatchExpressions = appendUnique(merged.MatchExpressions, added.MatchExpressions)
				merged.MatchFields = appendUnique(merged.MatchFields, added.MatchFields)
			}
			combined = append(combined, *merged)
		}
	}
	selector.NodeSelectorTerms = combined
}

func appendUnique(current, added []corev1.NodeSelectorRequirement) []corev1.NodeSelectorRequirement {
	for _, requirement := range added {
		if !slices.ContainsFunc(current, func(r corev1.NodeSelectorRequirement) bool { return reflect.DeepEqual(r, requirement) }) {
			current = append(current, *requirement.DeepCopy())
		}
	}
	return current
}

// ApplyNativeSelector preserves template constraints, including conflicting
// same-key values. It rejects management descriptions on direct Tasks: only the
// Job controller can resolve them to native candidates.
func ApplyNativeSelector(spec *corev1.PodSpec, selector map[string]string) error {
	if err := nodemetadata.ValidateSelector(selector); err != nil {
		return err
	}
	// Legacy compilation can leave placement alternatives on NodeSelector.
	// Preserve them as native requirements; do not replace same-key placement.
	legacyKeys := []string{}
	for key, value := range spec.NodeSelector {
		if strings.Contains(value, ",") {
			legacyKeys = append(legacyKeys, key)
		}
	}
	slices.Sort(legacyKeys)
	for _, key := range legacyKeys {
		values, err := nodemetadata.SelectorValues(spec.NodeSelector[key])
		if err != nil {
			return err
		}
		for _, value := range values {
			if len(validation.IsValidLabelValue(value)) != 0 {
				return fmt.Errorf("invalid native template selector %q", key)
			}
		}
		delete(spec.NodeSelector, key)
		AndRequired(spec, []corev1.NodeSelectorRequirement{{Key: key, Operator: corev1.NodeSelectorOpIn, Values: values}}, nil)
	}
	keys := make([]string, 0, len(selector))
	for key := range selector {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	expressions := []corev1.NodeSelectorRequirement{}
	for _, key := range keys {
		if nodemetadata.IsDescription(key) {
			return fmt.Errorf("management placement %q requires Job candidate resolution", key)
		}
		values, err := nodemetadata.SelectorValues(selector[key])
		if err != nil {
			return err
		}
		for _, value := range values {
			if len(validation.IsValidLabelValue(value)) != 0 {
				return fmt.Errorf("invalid native placement value for %q", key)
			}
		}
		// Preserve simple selectors where possible. A conflict becomes an AND
		// requirement, rather than overwriting the user's template.
		if len(values) == 1 && (spec.NodeSelector[key] == values[0] || !mapHas(spec.NodeSelector, key)) {
			if spec.NodeSelector == nil {
				spec.NodeSelector = map[string]string{}
			}
			spec.NodeSelector[key] = values[0]
		} else {
			expressions = append(expressions, corev1.NodeSelectorRequirement{Key: key, Operator: corev1.NodeSelectorOpIn, Values: values})
		}
	}
	AndRequired(spec, expressions, nil)
	return nil
}

func mapHas(values map[string]string, key string) bool { _, exists := values[key]; return exists }

// RestrictNames constrains candidates using native metadata.name, not hostname.
// A name is not an instance fence; discovery must reobserve replacement Nodes.
func RestrictNames(spec *corev1.PodSpec, names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("no native candidate nodes")
	}
	names = slices.Clone(names)
	slices.Sort(names)
	var fields [][]corev1.NodeSelectorRequirement
	for _, name := range slices.Compact(names) {
		fields = append(fields, []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{name}}})
	}
	AndRequired(spec, nil, fields)
	return nil
}

// MatchesPod checks only nodeName, native labels and required node affinity.
// Taints, capacity, topology and inter-Pod affinity remain scheduler decisions.
func MatchesPod(node *corev1.Node, spec *corev1.PodSpec) (bool, error) {
	if spec.NodeName != "" && spec.NodeName != node.Name {
		return false, nil
	}
	for key, value := range spec.NodeSelector {
		actual, exists := node.Labels[key]
		if !exists || actual != value {
			return false, nil
		}
	}
	if spec.Affinity == nil || spec.Affinity.NodeAffinity == nil || spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		return true, nil
	}
	selector, err := nodeaffinity.NewNodeSelector(spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution)
	if err != nil {
		return false, fmt.Errorf("invalid required node affinity: %w", err)
	}
	return selector.Match(node), nil
}

// ObservedNative builds a detached native view for scheduling. Native names are
// the discovered Kubernetes management name, never a presumed hostname label.
func ObservedNative(node *v1alpha1.Node) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: node.Name, UID: node.Status.KubernetesNodeUID, Labels: maps.Clone(node.Status.ObservedNodeLabels)}}
}
