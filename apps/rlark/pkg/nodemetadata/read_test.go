package nodemetadata

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestSharedCompatibilityFixturesAndReadOnlyPreview(t *testing.T) {
	data, err := os.ReadFile("testdata/compatibility.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name       string
		Node       v1alpha1.Node
		Key, Value string
		Exists     bool
		Categories []v1alpha1.NodeCategory
		Invalid    bool
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures {
		t.Run(f.Name, func(t *testing.T) {
			if f.Key != "" {
				value, exists := Description(&f.Node, f.Key)
				if value != f.Value || exists != f.Exists {
					t.Fatalf("value=%q exists=%t", value, exists)
				}
			} else {
				categories, err := Categories(&f.Node)
				if (err != nil) != f.Invalid || (!f.Invalid && !reflect.DeepEqual(categories, f.Categories)) {
					t.Fatalf("categories=%v err=%v", categories, err)
				}
			}
		})
	}
	nodes := []v1alpha1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "node", Annotations: map[string]string{"rlark.io/city": "canonical"}}, Status: v1alpha1.NodeStatus{ObservedNodeLabels: map[string]string{"rlark.io/city": "native"}}}}
	before := nodes[0].DeepCopy()
	rows := PreviewSelector(nodes, map[string]string{"rlark.io/city": "canonical"})
	if len(rows) != 1 || rows[0].LegacyMatch || !rows[0].CurrentMatch || rows[0].Error != "" {
		t.Fatalf("preview=%v", rows)
	}
	if !reflect.DeepEqual(nodes[0], *before) {
		t.Fatal("preview mutated snapshot")
	}
}

func TestDescriptionPresenceAndMapIsolation(t *testing.T) {
	n := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"rlark.io/city": "", "rlark.io/model": "generic"}, Labels: map[string]string{"rlark.io/city": "old", "rlark.io/gpu-model": "legacy"}}, Status: v1alpha1.NodeStatus{ObservedNodeLabels: map[string]string{"rlark.io/city": "native", "rlark.io/device-model": "observed", "business": "actual"}}}
	before := n.DeepCopy()
	for key, want := range map[string]string{"rlark.io/city": "", "rlark.io/gpu-model": "legacy", "rlark.io/device-model": "observed"} {
		got, exists := Description(n, key)
		if !exists || got != want {
			t.Fatalf("%s = %q/%t", key, got, exists)
		}
	}
	if !reflect.DeepEqual(n, before) {
		t.Fatal("reader mutated object")
	}
	delete(n.Annotations, "rlark.io/city")
	got, _ := Description(n, "rlark.io/city")
	if got != "old" {
		t.Fatal("deletion did not restore compatibility")
	}
	n.Annotations["rlark.io/gpu-model"] = ""
	got, _ = Description(n, "rlark.io/gpu-model")
	if got != "" {
		t.Fatal("empty specialized model fell through to generic")
	}
	if _, exists := Description(n, "business"); exists {
		t.Fatal("arbitrary backend key gained management semantics")
	}
}

func TestClassificationUsesOneSource(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		annotations, labels, observed map[string]string
		want                          []v1alpha1.NodeCategory
		invalid                       bool
	}{
		{"canonical false", map[string]string{"rlark.io/node-category-cloud": "false", "rlark.io/node-category": "cloud,robot"}, map[string]string{"rlark.io/node-category": "edge"}, nil, []v1alpha1.NodeCategory{}, false},
		{"partial canonical", map[string]string{"rlark.io/node-category-edge": "true"}, nil, map[string]string{"rlark.io/node-category-robot": "true"}, []v1alpha1.NodeCategory{v1alpha1.NodeCategoryEdge}, false},
		{"empty enum", map[string]string{"rlark.io/node-category": ""}, map[string]string{"rlark.io/node-category": "cloud"}, nil, []v1alpha1.NodeCategory{}, false},
		{"legacy map", nil, map[string]string{"rlark.io/node-category": "cloud", "rlark.io/node-category-edge": "true"}, map[string]string{"rlark.io/node-category": "robot"}, []v1alpha1.NodeCategory{v1alpha1.NodeCategoryCloud, v1alpha1.NodeCategoryEdge}, false},
		{"invalid canonical", map[string]string{"rlark.io/node-category-cloud": "yes"}, map[string]string{"rlark.io/node-category": "cloud"}, nil, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Annotations: maps.Clone(tc.annotations), Labels: maps.Clone(tc.labels)}, Status: v1alpha1.NodeStatus{ObservedNodeLabels: maps.Clone(tc.observed)}}
			before := n.DeepCopy()
			got, err := Categories(n)
			if (err != nil) != tc.invalid || (!tc.invalid && !reflect.DeepEqual(got, tc.want)) {
				t.Fatalf("categories=%v err=%v", got, err)
			}
			if !reflect.DeepEqual(n, before) {
				t.Fatal("mutated input")
			}
		})
	}
}

func TestSelectorUsesDescriptionsAndActualLabelsOnly(t *testing.T) {
	n := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"rlark.io/city": "上海", "arbitrary": "value", "rlark.io/node-category-edge": "true"}}, Spec: v1alpha1.NodeSpec{NodeLabels: map[string]string{"pending": "value"}}, Status: v1alpha1.NodeStatus{ObservedNodeLabels: map[string]string{"rlark.io/city": "native", "empty": "", "pool": "actual"}}}
	for _, tc := range []struct {
		selector map[string]string
		want     bool
	}{
		{map[string]string{"rlark.io/city": "北京, 上海"}, true}, {map[string]string{"rlark.io/city": "native"}, false}, {map[string]string{"arbitrary": "value"}, false}, {map[string]string{"pending": "value"}, false}, {map[string]string{"missing": ""}, false}, {map[string]string{"empty": ""}, true}, {map[string]string{"pool": "wrong, actual", "rlark.io/node-category": "cloud,edge"}, true},
	} {
		got, err := MatchesSelector(n, tc.selector)
		if err != nil || got != tc.want {
			t.Fatalf("selector=%v got=%t err=%v", tc.selector, got, err)
		}
	}
	for _, selector := range []map[string]string{{"pool": "a,,b"}, {"pool": "bad value"}, {"rlark.io/node-category-cloud": "yes"}} {
		if err := ValidateSelector(selector); err == nil {
			t.Fatalf("invalid selector accepted: %v", selector)
		}
	}
}
