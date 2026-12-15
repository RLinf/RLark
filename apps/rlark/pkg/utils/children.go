package utils

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	ParentUIDAnnotation     = "rlark.io/parent-uid"
	ChildTemplateAnnotation = "rlark.io/child-template"

	// parentLabelDigestPrefix marks a parent-name label value as a digest
	// rather than a name.
	parentLabelDigestPrefix = "sha256."
	// parentLabelDigestLength is the number of hexadecimal characters kept
	// after the prefix.
	parentLabelDigestLength = 32
	// parentNameSuffix turns a parent-name label key into the annotation key
	// that carries the same name verbatim.
	parentNameSuffix = "-name"
)

// ParentLabelValue returns the value a parent-name label must carry for a
// parent called name. It is always a deterministic digest of the name.
//
// The two namespaces do not have the same shape: a Kubernetes object name is a
// DNS subdomain of up to 253 characters, while a label value is limited to 63
// and to a narrower character set. Writing the name verbatim therefore makes
// every child write fail with an API validation error once the parent's name is
// long, which leaves the child uncreated and the parent unable to make
// progress.
//
// Digesting only the names that do not fit would make the stored form depend on
// the name, so every reader would have to reproduce the same length and
// character rules to know which form to expect. Digesting unconditionally keeps
// one shape for all parents: writers, readers and field indexes derive the same
// value from the same name without having to agree on anything else.
//
// The digest is not reversible, so it is evidence of membership only. It must
// never be used as an object name. The real parent identity always stays on the
// child in reversible form, in the controller OwnerReference, the parent UID
// annotation and the parent-name annotation.
func ParentLabelValue(name string) string {
	sum := sha256.Sum256([]byte(name))
	return parentLabelDigestPrefix + hex.EncodeToString(sum[:])[:parentLabelDigestLength]
}

// ParentNameAnnotation returns the annotation key that carries, verbatim, the
// parent name whose digest is stored under the given parent-name label key.
//
// The key is the label key with a "-name" suffix. A label key that already ends
// in "-name" keeps its key: labels and annotations are separate maps, so the
// same key can hold the digest in one and the name in the other without
// colliding, and doubling the suffix would only obscure the pairing.
func ParentNameAnnotation(label string) string {
	if label == "" {
		return ""
	}
	return strings.TrimSuffix(label, parentNameSuffix) + parentNameSuffix
}

// isParentLabelDigest reports whether value was produced by ParentLabelValue
// and therefore names no parent.
func isParentLabelDigest(value string) bool {
	rest, ok := strings.CutPrefix(value, parentLabelDigestPrefix)
	if !ok || len(rest) != parentLabelDigestLength {
		return false
	}
	_, err := hex.DecodeString(rest)
	return err == nil
}

// ParentLabelSelectors returns the label selectors that together match every
// child of a parent called name. Callers must run all of them and merge the
// results by object identity, because one object can match more than one.
//
// The first selector matches the canonical digest form. Children written before
// the digest existed carry the name verbatim, so a second selector covers them,
// but only when the name is a legal label value: a name that is not could never
// have been written verbatim in the first place, and asking the API server for
// it would be rejected as an invalid selector.
func ParentLabelSelectors(label, name string) []labels.Selector {
	if label == "" || name == "" {
		return nil
	}
	selectors := []labels.Selector{
		labels.SelectorFromSet(labels.Set{label: ParentLabelValue(name)}),
	}
	if len(validation.IsValidLabelValue(name)) == 0 {
		selectors = append(selectors, labels.SelectorFromSet(labels.Set{label: name}))
	}
	return selectors
}

// ParentName returns the parent name recorded on obj for the given parent-name
// label, or "" when the object records no usable name.
//
// It is the only supported way to read a parent name back off a child. The
// parent-name annotation is authoritative; a controller OwnerReference of the
// expected apiVersion and kind and a legacy verbatim label follow, in that
// order. Pass "" for apiVersion and kind when the label denotes something the
// child is not owned by, so that an unrelated controller is never read as the
// parent.
//
// A digest is never returned and is never parsed: callers that get "" must
// report the name as unknown instead of using the label value.
func ParentName(obj metav1.Object, apiVersion, kind, label string) string {
	if key := ParentNameAnnotation(label); key != "" {
		if name := obj.GetAnnotations()[key]; name != "" {
			return name
		}
	}
	if owner := metav1.GetControllerOf(obj); owner != nil && apiVersion != "" && kind != "" &&
		owner.APIVersion == apiVersion && owner.Kind == kind && owner.Name != "" {
		return owner.Name
	}
	if label != "" {
		if value := obj.GetLabels()[label]; value != "" && !isParentLabelDigest(value) {
			return value
		}
	}
	return ""
}

// ChildOwnership classifies one candidate child object against one parent.
type ChildOwnership string

const (
	// ChildOwned means ownership is proven by the canonical metadata.
	ChildOwned ChildOwnership = "Owned"
	// ChildAdoptable means ownership is proven, but only through a legacy form
	// that the caller must migrate to the canonical one.
	ChildAdoptable ChildOwnership = "Adoptable"
	// ChildForeign means the object provably does not belong to this parent, so
	// skipping it is safe.
	ChildForeign ChildOwnership = "Foreign"
	// ChildUnproven means ownership can neither be proven nor disproven. The
	// caller must refuse to act on the object instead of guessing.
	ChildUnproven ChildOwnership = "Unproven"
)

// ChildReason records the evidence a ChildOwnership was derived from, so
// callers can surface a stable cause instead of an opaque boolean.
type ChildReason string

const (
	// ReasonAuthoritativeMetadata is the canonical form: controller reference
	// plus parent UID and child template annotations.
	ReasonAuthoritativeMetadata ChildReason = "AuthoritativeMetadata"
	// ReasonLegacyOwnerReference is proven parent identity in an incomplete
	// canonical form, for example a controller reference without annotations.
	ReasonLegacyOwnerReference ChildReason = "LegacyOwnerReference"
	// ReasonLegacyLabel is the label-only form emitted by older controllers.
	ReasonLegacyLabel ChildReason = "LegacyLabel"
	// ReasonOwnedByOtherParent means the object records a different parent.
	ReasonOwnedByOtherParent ChildReason = "OwnedByOtherParent"
	// ReasonNoParentReference means nothing on the object refers to this parent.
	ReasonNoParentReference ChildReason = "NoParentReference"
	// ReasonConflictingMetadata means the ownership metadata contradicts itself
	// or the requested child template identity.
	ReasonConflictingMetadata ChildReason = "ConflictingOwnershipMetadata"
	// ReasonUnprovenOwnership means the available evidence is insufficient to
	// attribute the object to this parent.
	ReasonUnprovenOwnership ChildReason = "OwnershipUnproven"
)

// ParentRef identifies the parent an ownership decision is made against. It
// owns the only controller-reference comparison in the control plane; callers
// must not re-implement owner matching.
type ParentRef struct {
	UID        types.UID
	APIVersion string
	Kind       string
	Name       string
	// Label is the stable label legacy children are selected by. It may be
	// empty for parents that never emitted a label-only form.
	Label string
}

// Controls reports whether this parent is the controller recorded on obj.
func (p ParentRef) Controls(obj metav1.Object) bool {
	owner := metav1.GetControllerOf(obj)
	return owner != nil && owner.UID == p.UID && owner.APIVersion == p.APIVersion &&
		owner.Kind == p.Kind && owner.Name == p.Name
}

// labelled reports whether obj carries this parent's name label. Both stored
// forms count: the canonical digest, and the verbatim name written by older
// controllers, which is exactly the legacy form adoption exists for.
func (p ParentRef) labelled(obj metav1.Object) bool {
	if p.Label == "" {
		return false
	}
	value := obj.GetLabels()[p.Label]
	return value != "" && (value == ParentLabelValue(p.Name) || value == p.Name)
}

// ChildIndexKeys returns the parent names under which obj must be indexed so a
// parent of the given apiVersion and kind can find it with a field selector.
//
// Narrowing by index has to cover every form of ownership evidence that
// ClassifyChild accepts as proof. A child that carries only a controller
// OwnerReference is still Adoptable, so indexing by label alone would hide it
// from its own parent and silently leak it.
//
// The keys are parent names, which is also what callers that resolve a parent
// from an index key depend on. The label value is a digest and names nothing,
// so the name is taken from the OwnerReference and the parent-name annotation
// instead; the label contributes a key only in its legacy verbatim form, which
// is the one case where it is the sole evidence available.
func ChildIndexKeys(obj metav1.Object, apiVersion, kind, label string) []string {
	keys := make([]string, 0, 2)
	add := func(name string) {
		if name != "" && !slices.Contains(keys, name) {
			keys = append(keys, name)
		}
	}
	if owner := metav1.GetControllerOf(obj); owner != nil &&
		owner.APIVersion == apiVersion && owner.Kind == kind {
		add(owner.Name)
	}
	if label != "" {
		add(obj.GetAnnotations()[ParentNameAnnotation(label)])
		if value := obj.GetLabels()[label]; !isParentLabelDigest(value) {
			add(value)
		}
	}
	return keys
}

// ChildDecision is the evidence-carrying result of a classification.
type ChildDecision struct {
	Ownership ChildOwnership
	Reason    ChildReason
}

// Owned reports whether the caller may act on the child.
func (d ChildDecision) Owned() bool {
	return d.Ownership == ChildOwned || d.Ownership == ChildAdoptable
}

// Legacy reports whether the child still carries a legacy ownership form and
// has to be migrated to the canonical one.
func (d ChildDecision) Legacy() bool { return d.Ownership == ChildAdoptable }

func (d ChildDecision) err(obj metav1.Object, parent ParentRef) error {
	return fmt.Errorf("child %s is %s for %s %s: %s",
		obj.GetName(), d.Ownership, parent.Kind, parent.Name, d.Reason)
}

// ClassifyChild decides whether the caller may adopt or update obj as a child
// of parent. templateName is the child template identity, or "" for singleton
// children that have no template dimension.
//
// Every decision the caller must not act on is returned together with an
// error, including ChildUnproven: ownership that cannot be proven is refused
// rather than ignored, so the caller reports a blocked reconcile instead of
// mutating an object it may not own.
func ClassifyChild(obj metav1.Object, parent ParentRef, templateName string) (ChildDecision, error) {
	annotations := obj.GetAnnotations()
	uid, hasUID := annotations[ParentUIDAnnotation]
	template, hasTemplate := annotations[ChildTemplateAnnotation]
	owner := metav1.GetControllerOf(obj)
	controlled := parent.Controls(obj)
	uidMatches := hasUID && uid == string(parent.UID)
	templateMatches := hasTemplate == (templateName != "") && template == templateName

	decide := func(ownership ChildOwnership, reason ChildReason) (ChildDecision, error) {
		decision := ChildDecision{Ownership: ownership, Reason: reason}
		if decision.Owned() {
			return decision, nil
		}
		return decision, decision.err(obj, parent)
	}

	switch {
	case hasUID && !uidMatches:
		return decide(ChildForeign, ReasonOwnedByOtherParent)
	case owner != nil && !controlled:
		return decide(ChildForeign, ReasonOwnedByOtherParent)
	case controlled && uidMatches && templateMatches:
		return decide(ChildOwned, ReasonAuthoritativeMetadata)
	case controlled && !hasUID && !hasTemplate:
		// Written before the canonical annotations existed.
		return decide(ChildAdoptable, ReasonLegacyOwnerReference)
	case hasUID || hasTemplate || owner != nil:
		// Parent identity is present but incomplete or contradicts the
		// requested template, which means the name collides with a different
		// child of the same parent.
		return decide(ChildUnproven, ReasonConflictingMetadata)
	case parent.labelled(obj):
		return decide(ChildAdoptable, ReasonLegacyLabel)
	default:
		return decide(ChildUnproven, ReasonUnprovenOwnership)
	}
}

// ClassifyRemovedChild decides whether the caller may stop or delete obj as a
// child of parent that is no longer desired. legacyNames are the names the
// parent could have given its children before the canonical metadata existed;
// child names are never assumed to be reversible.
//
// ChildForeign is returned without an error because skipping another parent's
// object is the correct outcome. ChildUnproven is returned with an error: a
// label-only object that cannot be attributed to this parent must block the
// reconcile rather than be deleted on a guess.
func ClassifyRemovedChild(obj metav1.Object, parent ParentRef, legacyNames []string) (ChildDecision, error) {
	annotations := obj.GetAnnotations()
	uid, hasUID := annotations[ParentUIDAnnotation]
	_, hasTemplate := annotations[ChildTemplateAnnotation]
	owner := metav1.GetControllerOf(obj)
	controlled := parent.Controls(obj)
	uidMatches := hasUID && uid == string(parent.UID)

	switch {
	case hasUID && !uidMatches:
		return ChildDecision{ChildForeign, ReasonOwnedByOtherParent}, nil
	case owner != nil && !controlled:
		return ChildDecision{ChildForeign, ReasonOwnedByOtherParent}, nil
	case controlled && uidMatches && hasTemplate:
		return ChildDecision{ChildOwned, ReasonAuthoritativeMetadata}, nil
	case controlled || uidMatches:
		return ChildDecision{ChildAdoptable, ReasonLegacyOwnerReference}, nil
	case hasTemplate:
		// Template identity without parent identity cannot be attributed.
		decision := ChildDecision{ChildUnproven, ReasonConflictingMetadata}
		return decision, decision.err(obj, parent)
	case !parent.labelled(obj):
		return ChildDecision{ChildForeign, ReasonNoParentReference}, nil
	}

	for _, name := range legacyNames {
		if name == obj.GetName() {
			return ChildDecision{ChildAdoptable, ReasonLegacyLabel}, nil
		}
	}
	decision := ChildDecision{ChildUnproven, ReasonUnprovenOwnership}
	return decision, decision.err(obj, parent)
}

// ApplyOwnedMetadata writes the labels and annotations a parent owns onto a
// child and reports whether any stored value changed.
//
// Proving ownership and carrying the discovery metadata are separate contracts.
// A child written by an earlier control plane can hold complete ownership
// evidence and still miss the label a reader selects by or the annotation a
// reader reads the parent name from, so a caller must converge the metadata on
// every reconcile instead of treating proven ownership as proof of the current
// format.
//
// Only the keys the parent owns are considered, and a key already holding the
// wanted value is left alone, so a caller that converges on every reconcile
// issues no write once the child has caught up.
func ApplyOwnedMetadata(obj metav1.Object, ownedLabels, ownedAnnotations map[string]string) bool {
	changed := false
	if len(ownedLabels) > 0 {
		current := obj.GetLabels()
		for key, value := range ownedLabels {
			if current[key] == value {
				continue
			}
			if current == nil {
				current = map[string]string{}
			}
			current[key] = value
			changed = true
		}
		if changed {
			obj.SetLabels(current)
		}
	}
	for key, value := range ownedAnnotations {
		if obj.GetAnnotations()[key] == value {
			continue
		}
		obj.SetAnnotations(MergeAnnotations(obj.GetAnnotations(), map[string]string{key: value}))
		changed = true
	}
	return changed
}

func MergeAnnotations(existing, owned map[string]string) map[string]string {
	merged := make(map[string]string, len(existing)+len(owned))
	for key, value := range existing {
		merged[key] = value
	}
	for key, value := range owned {
		if value == "" {
			delete(merged, key)
		} else {
			merged[key] = value
		}
	}
	return merged
}
