package nodeplacement

import (
	"reflect"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestConjunctionNeverWidensAndIsIdempotent(t *testing.T) {
	for _, terms := range [][]corev1.NodeSelectorTerm{nil, {{}}, {{MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"a"}}}}, {MatchFields: []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{"node-b"}}}}}} {
		spec := &corev1.PodSpec{Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: terms}}}}
		before := spec.DeepCopy()
		if err := ApplyNativeSelector(spec, map[string]string{"pool": "training,inference"}); err != nil {
			t.Fatal(err)
		}
		if err := RestrictNames(spec, []string{"node-a"}); err != nil {
			t.Fatal(err)
		}
		once := spec.DeepCopy()
		_ = ApplyNativeSelector(spec, map[string]string{"pool": "training,inference"})
		_ = RestrictNames(spec, []string{"node-a"})
		if !reflect.DeepEqual(once, spec) {
			t.Fatal("repeated composition changed requirements")
		}
		for _, name := range []string{"node-a", "node-b"} {
			for _, zone := range []string{"a", "b"} {
				for _, pool := range []string{"training", "other"} {
					n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"zone": zone, "pool": pool}}}
					old, err := MatchesPod(n, before)
					if err != nil {
						t.Fatal(err)
					}
					next, err := MatchesPod(n, spec)
					if err != nil {
						t.Fatal(err)
					}
					if next && (!old || name != "node-a" || pool != "training") {
						t.Fatalf("constraints widened: %#v", n)
					}
				}
			}
		}
	}
}

func TestAndRequiredCombinesORBranches(t *testing.T) {
	spec := &corev1.PodSpec{Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{
		{MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"edge"}}}},
		{MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"center"}}}},
	}}}}}
	var added []corev1.NodeSelectorTerm
	for _, name := range []string{"node-a", "node-b"} {
		added = append(added, corev1.NodeSelectorTerm{
			MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "pool", Operator: corev1.NodeSelectorOpIn, Values: []string{"training"}}},
			MatchFields:      []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{name}}},
		})
	}
	input := (&corev1.NodeSelector{NodeSelectorTerms: added}).DeepCopy()
	expressions := added[0].MatchExpressions
	var fields [][]corev1.NodeSelectorRequirement
	for _, term := range added {
		fields = append(fields, term.MatchFields)
	}
	AndRequired(spec, expressions, fields)
	if !reflect.DeepEqual(added, input.NodeSelectorTerms) {
		t.Fatal("input terms mutated")
	}
	if terms := spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms; len(terms) != 4 {
		t.Fatalf("terms=%#v, want four AND combinations", terms)
	}
	// Repeated OR composition may add terms, but must preserve the matching set.
	AndRequired(spec, expressions, fields)
	for _, name := range []string{"node-a", "node-b", "node-c"} {
		for _, zone := range []string{"edge", "center", "other"} {
			for _, pool := range []string{"training", "other"} {
				node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"zone": zone, "pool": pool}}}
				got, err := MatchesPod(node, spec)
				if err != nil || got != (name != "node-c" && zone != "other" && pool == "training") {
					t.Fatalf("node=%#v matched=%t err=%v", node, got, err)
				}
			}
		}
	}
}

func TestAndRequiredPreservesEmptyTerms(t *testing.T) {
	nodeTerm := corev1.NodeSelectorTerm{MatchFields: []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{"node-a"}}}}
	for _, tt := range []struct {
		name     string
		original *corev1.NodeSelector
		added    []corev1.NodeSelectorTerm
		want     []string
	}{
		{"no additions", nil, nil, []string{"node-a", "node-b"}},
		{"new empty term", nil, []corev1.NodeSelectorTerm{{}}, nil},
		{"empty original selector", &corev1.NodeSelector{}, []corev1.NodeSelectorTerm{nodeTerm}, nil},
		{"empty original term", &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{}}}, []corev1.NodeSelectorTerm{nodeTerm}, nil},
		{"empty addition", &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{nodeTerm}}, []corev1.NodeSelectorTerm{{}}, nil},
		{"OR includes empty branch", nil, []corev1.NodeSelectorTerm{{}, nodeTerm}, []string{"node-a"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec := &corev1.PodSpec{Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: tt.original}}}
			var fields [][]corev1.NodeSelectorRequirement
			for _, term := range tt.added {
				fields = append(fields, term.MatchFields)
			}
			AndRequired(spec, nil, fields)
			AndRequired(spec, nil, fields)
			for _, name := range []string{"node-a", "node-b"} {
				got, err := MatchesPod(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}, spec)
				if err != nil || got != slices.Contains(tt.want, name) {
					t.Fatalf("node=%s matched=%t err=%v", name, got, err)
				}
			}
		})
	}
}

func TestRestrictNamesUsesSingleValueFieldSelectors(t *testing.T) {
	zone := corev1.NodeSelectorRequirement{Key: "zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"a"}}
	pool := corev1.NodeSelectorRequirement{Key: "pool", Operator: corev1.NodeSelectorOpIn, Values: []string{"training"}}
	for _, tt := range []struct {
		name     string
		selector *corev1.NodeSelector
		want     int
	}{
		{"unconstrained", nil, 2},
		{"existing expression", &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{zone}}}}, 2},
		{"existing OR", &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{zone}}, {MatchExpressions: []corev1.NodeSelectorRequirement{pool}}}}, 4},
		{"existing name", &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchFields: []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{"node-b"}}}}}}, 2},
		{"excluded name", &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchFields: []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpNotIn, Values: []string{"node-a"}}}}}}, 2},
		{"empty selector", &corev1.NodeSelector{}, 0},
		{"empty branch", &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{}}}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec := &corev1.PodSpec{NodeSelector: map[string]string{"arch": "arm"}, Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: tt.selector}}}
			before := spec.DeepCopy()
			names := []string{"node-b", "node-a", "node-b"}
			if err := RestrictNames(spec, names); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(names, []string{"node-b", "node-a", "node-b"}) {
				t.Fatal("candidate slice mutated")
			}
			terms := spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
			if len(terms) != tt.want {
				t.Fatalf("terms=%#v, want %d branches", terms, tt.want)
			}
			for _, term := range terms {
				for _, field := range term.MatchFields {
					if len(field.Values) != 1 {
						t.Fatalf("invalid multi-value field selector: %#v", field)
					}
				}
			}
			if err := RestrictNames(spec, []string{"node-a", "node-b"}); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"node-a", "node-b", "node-c"} {
				for _, zoneValue := range []string{"a", "b"} {
					for _, poolValue := range []string{"training", "other"} {
						for _, arch := range []string{"arm", "amd64"} {
							node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"zone": zoneValue, "pool": poolValue, "arch": arch}}}
							old, err := MatchesPod(node, before)
							if err != nil {
								t.Fatal(err)
							}
							got, err := MatchesPod(node, spec)
							if err != nil || got != (old && name != "node-c") {
								t.Fatalf("node=%#v matched=%t err=%v", node, got, err)
							}
						}
					}
				}
			}
		})
	}
}

func TestSameKeyTemplateConflictAndMissingEmptyLabel(t *testing.T) {
	spec := &corev1.PodSpec{NodeSelector: map[string]string{"pool": "original"}}
	if err := ApplyNativeSelector(spec, map[string]string{"pool": "new"}); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"original", "new"} {
		matched, err := MatchesPod(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"pool": value}}}, spec)
		if err != nil || matched {
			t.Fatal("same-key conflict was overwritten")
		}
	}
	if matched, _ := MatchesPod(&corev1.Node{}, &corev1.PodSpec{NodeSelector: map[string]string{"missing": ""}}); matched {
		t.Fatal("absent label matched empty")
	}
	if err := ApplyNativeSelector(&corev1.PodSpec{}, map[string]string{"rlark.io/city": "city"}); err == nil {
		t.Fatal("unresolved management predicate accepted")
	}
	if err := RestrictNames(&corev1.PodSpec{}, nil); err == nil {
		t.Fatal("empty candidates widened placement")
	}
}
