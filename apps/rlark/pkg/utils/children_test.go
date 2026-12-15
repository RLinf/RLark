package utils

import (
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	testAPIVersion = "rlinf.io/v1alpha1"
	testKind       = "Workflow"
	testLabel      = "parent"
)

func testParent() ParentRef {
	return ParentRef{
		UID:        "uid",
		APIVersion: testAPIVersion,
		Kind:       testKind,
		Name:       "wf",
		Label:      testLabel,
	}
}

func controllerRef(uid string) []metav1.OwnerReference {
	return controllerRefNamed("wf", uid)
}

func controllerRefNamed(name, uid string) []metav1.OwnerReference {
	controller := true
	return []metav1.OwnerReference{{
		APIVersion: testAPIVersion,
		Kind:       testKind,
		Name:       name,
		UID:        types.UID(uid),
		Controller: &controller,
	}}
}

// TestClassifyChild pins the contract that an attribution the controller
// cannot prove is reported as an error, so the caller cannot mutate the child
// by accident.
func TestClassifyChild(t *testing.T) {
	tests := []struct {
		name          string
		meta          metav1.ObjectMeta
		template      string
		wantOwnership ChildOwnership
		wantReason    ChildReason
		wantErr       bool
	}{
		{
			name: "canonical metadata",
			meta: metav1.ObjectMeta{
				Name:            ChildName("wf", "step"),
				Labels:          map[string]string{testLabel: "wf"},
				Annotations:     map[string]string{ParentUIDAnnotation: "uid", ChildTemplateAnnotation: "step"},
				OwnerReferences: controllerRef("uid"),
			},
			template:      "step",
			wantOwnership: ChildOwned,
			wantReason:    ReasonAuthoritativeMetadata,
		},
		{
			name: "owner reference without canonical annotations is adoptable",
			meta: metav1.ObjectMeta{
				Name:            ChildName("wf", "step"),
				OwnerReferences: controllerRef("uid"),
			},
			template:      "step",
			wantOwnership: ChildAdoptable,
			wantReason:    ReasonLegacyOwnerReference,
		},
		{
			name: "label alone is adoptable",
			meta: metav1.ObjectMeta{
				Name:   ChildName("wf", "step"),
				Labels: map[string]string{testLabel: "wf"},
			},
			template:      "step",
			wantOwnership: ChildAdoptable,
			wantReason:    ReasonLegacyLabel,
		},
		{
			name:          "no ownership evidence is rejected",
			meta:          metav1.ObjectMeta{Name: ChildName("wf", "step")},
			template:      "step",
			wantOwnership: ChildUnproven,
			wantReason:    ReasonUnprovenOwnership,
			wantErr:       true,
		},
		{
			name: "another parent uid is foreign",
			meta: metav1.ObjectMeta{
				Name:        ChildName("wf", "step"),
				Labels:      map[string]string{testLabel: "wf"},
				Annotations: map[string]string{ParentUIDAnnotation: "other"},
			},
			template:      "step",
			wantOwnership: ChildForeign,
			wantReason:    ReasonOwnedByOtherParent,
			wantErr:       true,
		},
		{
			name: "another parent owner reference is foreign",
			meta: metav1.ObjectMeta{
				Name:            ChildName("wf", "step"),
				Labels:          map[string]string{testLabel: "wf"},
				OwnerReferences: controllerRef("other"),
			},
			template:      "step",
			wantOwnership: ChildForeign,
			wantReason:    ReasonOwnedByOtherParent,
			wantErr:       true,
		},
		{
			name: "template mismatch is rejected",
			meta: metav1.ObjectMeta{
				Name:            ChildName("wf", "step"),
				Annotations:     map[string]string{ParentUIDAnnotation: "uid", ChildTemplateAnnotation: "other"},
				OwnerReferences: controllerRef("uid"),
			},
			template:      "step",
			wantOwnership: ChildUnproven,
			wantReason:    ReasonConflictingMetadata,
			wantErr:       true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision, err := ClassifyChild(&tt.meta, testParent(), tt.template)
			assertDecision(t, "ClassifyChild", decision, err, tt.wantOwnership, tt.wantReason, tt.wantErr)
		})
	}
}

// TestClassifyRemovedChildRequiresAuthoritativeIdentity pins the asymmetry of
// the removal path: another parent's object is skipped silently, while an
// object that cannot be attributed at all blocks the reconcile instead of
// being deleted on a guess.
func TestClassifyRemovedChildRequiresAuthoritativeIdentity(t *testing.T) {
	tests := []struct {
		name          string
		meta          metav1.ObjectMeta
		legacyNames   []string
		wantOwnership ChildOwnership
		wantReason    ChildReason
		wantErr       bool
	}{
		{
			name: "canonical metadata",
			meta: metav1.ObjectMeta{
				Name:            ChildName("wf", "old"),
				Annotations:     map[string]string{ParentUIDAnnotation: "uid", ChildTemplateAnnotation: "old"},
				OwnerReferences: controllerRef("uid"),
			},
			wantOwnership: ChildOwned,
			wantReason:    ReasonAuthoritativeMetadata,
		},
		{
			name:          "matching owner only",
			meta:          metav1.ObjectMeta{Name: "arbitrary", OwnerReferences: controllerRef("uid")},
			wantOwnership: ChildAdoptable,
			wantReason:    ReasonLegacyOwnerReference,
		},
		{
			name:          "matching parent uid",
			meta:          metav1.ObjectMeta{Name: "arbitrary", Annotations: map[string]string{ParentUIDAnnotation: "uid"}},
			wantOwnership: ChildAdoptable,
			wantReason:    ReasonLegacyOwnerReference,
		},
		{
			name: "recorded legacy name proves a label-only child",
			meta: metav1.ObjectMeta{
				Name:   ChildName("wf", "old"),
				Labels: map[string]string{testLabel: "wf"},
			},
			legacyNames:   []string{ChildName("wf", "old")},
			wantOwnership: ChildAdoptable,
			wantReason:    ReasonLegacyLabel,
		},
		{
			name: "unrecorded label-only child is rejected",
			meta: metav1.ObjectMeta{
				Name:   "wf-unrelated",
				Labels: map[string]string{testLabel: "wf"},
			},
			legacyNames:   []string{ChildName("wf", "old")},
			wantOwnership: ChildUnproven,
			wantReason:    ReasonUnprovenOwnership,
			wantErr:       true,
		},
		{
			name:          "no parent reference is skipped",
			meta:          metav1.ObjectMeta{Name: ChildName("wf", "old")},
			legacyNames:   []string{ChildName("wf", "old")},
			wantOwnership: ChildForeign,
			wantReason:    ReasonNoParentReference,
		},
		{
			name: "conflicting owner",
			meta: metav1.ObjectMeta{
				Name:            ChildName("wf", "old"),
				Labels:          map[string]string{testLabel: "wf"},
				OwnerReferences: controllerRef("other"),
			},
			legacyNames:   []string{ChildName("wf", "old")},
			wantOwnership: ChildForeign,
			wantReason:    ReasonOwnedByOtherParent,
		},
		{
			name: "conflicting uid",
			meta: metav1.ObjectMeta{
				Name:        ChildName("wf", "old"),
				Labels:      map[string]string{testLabel: "wf"},
				Annotations: map[string]string{ParentUIDAnnotation: "other"},
			},
			legacyNames:   []string{ChildName("wf", "old")},
			wantOwnership: ChildForeign,
			wantReason:    ReasonOwnedByOtherParent,
		},
		{
			name: "template without parent identity is rejected",
			meta: metav1.ObjectMeta{
				Name:        ChildName("wf", "old"),
				Labels:      map[string]string{testLabel: "wf"},
				Annotations: map[string]string{ChildTemplateAnnotation: "old"},
			},
			legacyNames:   []string{ChildName("wf", "old")},
			wantOwnership: ChildUnproven,
			wantReason:    ReasonConflictingMetadata,
			wantErr:       true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision, err := ClassifyRemovedChild(&tt.meta, testParent(), tt.legacyNames)
			assertDecision(t, "ClassifyRemovedChild", decision, err, tt.wantOwnership, tt.wantReason, tt.wantErr)
		})
	}
}

// TestParentLabelValue pins the constraint the helper exists for: a parent name
// is allowed to be longer than a label value, so stamping it verbatim makes the
// API server reject every child write and leaves the parent unable to create a
// child at all. The answer is one shape for every name, so that no reader has to
// reproduce the length and character rules to know which form to expect.
func TestParentLabelValue(t *testing.T) {
	// A Kubernetes object name may be a 253-character DNS subdomain. This one is
	// the shape that broke in practice: a name repeated past the 63-character
	// label value limit.
	longName := strings.Repeat("test1test2test3test4", 11) + "test1test2ab"
	if len(longName) != 232 {
		t.Fatalf("fixture name is %d characters, want 232", len(longName))
	}

	tests := []struct {
		name       string
		parentName string
	}{
		{name: "short name is digested", parentName: "wf"},
		{name: "name at the limit is digested", parentName: strings.Repeat("a", 63)},
		{name: "name past the limit is digested", parentName: strings.Repeat("a", 64)},
		{name: "reported name is digested", parentName: longName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParentLabelValue(tt.parentName)
			if errs := validation.IsValidLabelValue(got); len(errs) != 0 {
				t.Fatalf("ParentLabelValue(%d chars) = %q, not a valid label value: %v",
					len(tt.parentName), got, errs)
			}
			if got == tt.parentName {
				t.Fatalf("ParentLabelValue(%d chars) returned the name verbatim", len(tt.parentName))
			}
			if !isParentLabelDigest(got) {
				t.Fatalf("ParentLabelValue(%q) = %q, not recognised as a digest", tt.parentName, got)
			}
			// Writers, readers and field indexes never exchange the value, so it
			// has to be reproducible from the name alone.
			if again := ParentLabelValue(tt.parentName); again != got {
				t.Fatalf("ParentLabelValue(%q) is not deterministic: %q then %q", tt.parentName, got, again)
			}
		})
	}

	// Two parents must not share a value, or one would adopt the other's child.
	if ParentLabelValue(longName) == ParentLabelValue(longName+"x") {
		t.Fatal("ParentLabelValue collapses distinct long names to the same value")
	}
}

// TestParentNameAnnotation pins the pairing between the label that carries the
// digest and the annotation that carries the name. A reader derives one key from
// the other, so the two must never drift apart.
func TestParentNameAnnotation(t *testing.T) {
	tests := []struct {
		label string
		want  string
	}{
		{label: "rlinf.io/job", want: "rlinf.io/job-name"},
		{label: "rlinf.io/workflow", want: "rlinf.io/workflow-name"},
		{label: "rlinf.io/domain", want: "rlinf.io/domain-name"},
		// A label key that already names a name keeps its key: labels and
		// annotations are separate maps, so there is nothing to collide with.
		{label: "rlark.io/task-name", want: "rlark.io/task-name"},
		{label: "rlark.io/local-pod-name", want: "rlark.io/local-pod-name"},
		{label: "", want: ""},
	}
	for _, tt := range tests {
		if got := ParentNameAnnotation(tt.label); got != tt.want {
			t.Fatalf("ParentNameAnnotation(%q) = %q, want %q", tt.label, got, tt.want)
		}
		// Deriving twice must not keep appending suffixes.
		if got := ParentNameAnnotation(ParentNameAnnotation(tt.label)); got != tt.want {
			t.Fatalf("ParentNameAnnotation is not idempotent for %q: %q", tt.label, got)
		}
	}
}

// TestParentLabelSelectors pins what a reader must ask the API server for. The
// digest selector is always present; the verbatim selector is added only when
// the name could legally have been written into a label, because a name that
// could not would make the request itself invalid.
func TestParentLabelSelectors(t *testing.T) {
	const shortName = "wf"
	longName := strings.Repeat("long-parent-name", 10)

	short := ParentLabelSelectors(testLabel, shortName)
	if len(short) != 2 {
		t.Fatalf("ParentLabelSelectors(%q) returned %d selectors, want 2", shortName, len(short))
	}
	if !short[0].Matches(labels.Set{testLabel: ParentLabelValue(shortName)}) {
		t.Fatalf("ParentLabelSelectors(%q) does not match the digest form", shortName)
	}
	if !short[1].Matches(labels.Set{testLabel: shortName}) {
		t.Fatalf("ParentLabelSelectors(%q) does not match the legacy verbatim form", shortName)
	}

	long := ParentLabelSelectors(testLabel, longName)
	if len(long) != 1 {
		t.Fatalf("ParentLabelSelectors(long name) returned %d selectors, want 1", len(long))
	}
	if !long[0].Matches(labels.Set{testLabel: ParentLabelValue(longName)}) {
		t.Fatal("ParentLabelSelectors(long name) does not match the digest form")
	}

	if got := ParentLabelSelectors("", shortName); got != nil {
		t.Fatalf("ParentLabelSelectors with no label = %v, want nil", got)
	}
	if got := ParentLabelSelectors(testLabel, ""); got != nil {
		t.Fatalf("ParentLabelSelectors with no name = %v, want nil", got)
	}
}

// TestParentName pins the only supported way to read a parent name back off a
// child, including the rule that a digest is never a name.
func TestParentName(t *testing.T) {
	parentName := strings.Repeat("long-parent-name", 10)
	annotationKey := ParentNameAnnotation(testLabel)

	tests := []struct {
		name string
		meta metav1.ObjectMeta
		want string
	}{
		{
			name: "annotation is authoritative",
			meta: metav1.ObjectMeta{
				Labels:      map[string]string{testLabel: ParentLabelValue(parentName)},
				Annotations: map[string]string{annotationKey: parentName},
			},
			want: parentName,
		},
		{
			name: "annotation wins over a stale verbatim label",
			meta: metav1.ObjectMeta{
				Labels:      map[string]string{testLabel: "stale"},
				Annotations: map[string]string{annotationKey: "current"},
			},
			want: "current",
		},
		{
			name: "controller reference is the first fallback",
			meta: metav1.ObjectMeta{
				Labels:          map[string]string{testLabel: ParentLabelValue(parentName)},
				OwnerReferences: controllerRefNamed(parentName, "parent-uid"),
			},
			want: parentName,
		},
		{
			name: "legacy verbatim label is the last fallback",
			meta: metav1.ObjectMeta{Labels: map[string]string{testLabel: "wf"}},
			want: "wf",
		},
		{
			name: "a digest is never returned as a name",
			meta: metav1.ObjectMeta{Labels: map[string]string{testLabel: ParentLabelValue(parentName)}},
			want: "",
		},
		{
			name: "nothing recorded",
			meta: metav1.ObjectMeta{},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParentName(&tt.meta, testAPIVersion, testKind, testLabel); got != tt.want {
				t.Fatalf("ParentName() = %q, want %q", got, tt.want)
			}
		})
	}

	// A controller of another kind is not this parent, so it must not be read as
	// one. Callers that pass no kind opt out of the fallback entirely.
	unrelated := metav1.ObjectMeta{OwnerReferences: controllerRefNamed(parentName, "parent-uid")}
	if got := ParentName(&unrelated, "other/v1", "Other", testLabel); got != "" {
		t.Fatalf("ParentName() = %q for an unrelated controller, want \"\"", got)
	}
	if got := ParentName(&unrelated, "", "", testLabel); got != "" {
		t.Fatalf("ParentName() = %q without an expected kind, want \"\"", got)
	}
}

// TestClassifyChildMatchesDigestedParentLabel pins that the legacy-label
// evidence keeps working now that every parent name is digested: the reader
// derives the stored value the same way the writer did, instead of comparing
// against the raw name and declaring its own child foreign.
func TestClassifyChildMatchesDigestedParentLabel(t *testing.T) {
	parent := testParent()
	parent.Name = strings.Repeat("long-parent-name", 10)

	child := metav1.ObjectMeta{
		Name:   ChildName(parent.Name, "step"),
		Labels: map[string]string{testLabel: ParentLabelValue(parent.Name)},
	}
	decision, err := ClassifyChild(&child, parent, "step")
	assertDecision(t, "ClassifyChild", decision, err, ChildAdoptable, ReasonLegacyLabel, false)

	// A different parent's digest is not this parent's evidence.
	otherChild := metav1.ObjectMeta{
		Name:   ChildName(parent.Name, "step"),
		Labels: map[string]string{testLabel: ParentLabelValue(parent.Name + "x")},
	}
	decision, err = ClassifyChild(&otherChild, parent, "step")
	assertDecision(t, "ClassifyChild", decision, err, ChildUnproven, ReasonUnprovenOwnership, true)
}

// TestLegacyChildrenOfShortParentAreUnaffected pins that making the digest
// unconditional changes nothing for data written before it existed. A parent
// whose name fits in a label value now stores a digest, so the verbatim value an
// older controller wrote is recognised as the legacy form it is: such a child is
// still attributed, still deletable and still indexed under its parent's name.
func TestLegacyChildrenOfShortParentAreUnaffected(t *testing.T) {
	parent := testParent()
	if errs := validation.IsValidLabelValue(parent.Name); len(errs) != 0 {
		t.Fatalf("fixture parent name %q never fit in a label value, so it proves nothing", parent.Name)
	}

	// The form an older controller wrote: name label only, no controller
	// reference and no canonical annotations.
	legacy := metav1.ObjectMeta{
		Name:   ChildName(parent.Name, "step"),
		Labels: map[string]string{testLabel: parent.Name},
	}

	decision, err := ClassifyChild(&legacy, parent, "step")
	assertDecision(t, "ClassifyChild", decision, err, ChildAdoptable, ReasonLegacyLabel, false)

	decision, err = ClassifyRemovedChild(&legacy, parent, []string{legacy.Name})
	assertDecision(t, "ClassifyRemovedChild", decision, err, ChildAdoptable, ReasonLegacyLabel, false)

	if keys := ChildIndexKeys(&legacy, testAPIVersion, testKind, testLabel); !slices.Equal(keys, []string{parent.Name}) {
		t.Fatalf("ChildIndexKeys() = %v, want %v; the parent could no longer narrow its List to this child",
			keys, []string{parent.Name})
	}

	// The same child, already migrated to the digest, is indexed under the name
	// the annotation carries rather than under the digest.
	migrated := metav1.ObjectMeta{
		Name:        legacy.Name,
		Labels:      map[string]string{testLabel: ParentLabelValue(parent.Name)},
		Annotations: map[string]string{ParentNameAnnotation(testLabel): parent.Name},
	}
	if keys := ChildIndexKeys(&migrated, testAPIVersion, testKind, testLabel); !slices.Equal(keys, []string{parent.Name}) {
		t.Fatalf("ChildIndexKeys() = %v, want %v", keys, []string{parent.Name})
	}
}

// TestLongParentNameHasNoLabelOnlyLegacyChildren pins why the removal path may
// treat a raw-name label as no reference at all.
//
// ClassifyRemovedChild declares an object with no recognised parent label
// foreign and skips it. For a parent whose name is too long for a label value
// that looks like it could strand a legacy child, but no such child can exist:
// the older controller stamped the raw name into the label, and that write never
// reached the API server. The only legacy form that can exist under a long
// parent name is the one carrying a controller reference.
func TestLongParentNameHasNoLabelOnlyLegacyChildren(t *testing.T) {
	parent := testParent()
	parent.Name = strings.Repeat("long-parent-name", 10)

	if errs := validation.IsValidLabelValue(parent.Name); len(errs) == 0 {
		t.Fatalf("fixture parent name %q fits in a label value, so it proves nothing", parent.Name)
	}
	if errs := validation.IsDNS1123Subdomain(parent.Name); len(errs) > 0 {
		t.Fatalf("fixture parent name %q is not a valid object name: %v", parent.Name, errs)
	}

	// An unrelated value in the label is not this parent's evidence; the value
	// the older controller would have written could never have been stored.
	rawLabelled := metav1.ObjectMeta{
		Name:   ChildName(parent.Name, "step"),
		Labels: map[string]string{testLabel: "some-other-parent"},
	}
	decision, err := ClassifyRemovedChild(&rawLabelled, parent, []string{rawLabelled.Name})
	assertDecision(t, "ClassifyRemovedChild", decision, err, ChildForeign, ReasonNoParentReference, false)
}

// TestLongParentNameResolvesChildThroughOwnerReference pins the fallback the
// digest depends on. A digested label value is evidence of membership but not
// of identity: it resolves to no parent name. Both the index and the removal
// path therefore have to recover the real parent from the controller reference
// that the same writer always stamps alongside the label.
func TestLongParentNameResolvesChildThroughOwnerReference(t *testing.T) {
	parent := testParent()
	parent.Name = strings.Repeat("long-parent-name", 10)
	digest := ParentLabelValue(parent.Name)

	child := metav1.ObjectMeta{
		Name:            ChildName(parent.Name, "step"),
		Labels:          map[string]string{testLabel: digest},
		OwnerReferences: controllerRefNamed(parent.Name, string(parent.UID)),
	}

	keys := ChildIndexKeys(&child, testAPIVersion, testKind, testLabel)
	// The digest names no parent, so it must never become a key: an index keyed
	// by it would answer a lookup no parent can make.
	if !slices.Equal(keys, []string{parent.Name}) {
		t.Fatalf("ChildIndexKeys() = %v, want %v", keys, []string{parent.Name})
	}

	decision, err := ClassifyChild(&child, parent, "step")
	assertDecision(t, "ClassifyChild", decision, err, ChildAdoptable, ReasonLegacyOwnerReference, false)

	// Removal reaches the controller reference before it ever consults the
	// label, so a digested parent never fails to clean up its own child.
	decision, err = ClassifyRemovedChild(&child, parent, nil)
	assertDecision(t, "ClassifyRemovedChild", decision, err, ChildAdoptable, ReasonLegacyOwnerReference, false)
}

func assertDecision(
	t *testing.T, fn string, decision ChildDecision, err error,
	wantOwnership ChildOwnership, wantReason ChildReason, wantErr bool,
) {
	t.Helper()
	if decision.Ownership != wantOwnership || decision.Reason != wantReason {
		t.Fatalf("%s() = %v/%v, want %v/%v", fn,
			decision.Ownership, decision.Reason, wantOwnership, wantReason)
	}
	if wantErr && err == nil {
		t.Fatalf("%s() returned no error for %v/%v", fn, wantOwnership, wantReason)
	}
	if !wantErr && err != nil {
		t.Fatalf("%s() returned unexpected error: %v", fn, err)
	}
}
