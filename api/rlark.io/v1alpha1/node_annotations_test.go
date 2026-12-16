package v1alpha1

import (
	"strings"
	"testing"
)

func TestNodeAnnotationsValidationAndRevision(t *testing.T) {
	for _, annotations := range []map[string]string{
		nil, {}, {"example.com/note": "spaces\n中文: {\"json\": true}"}, {"empty": ""},
	} {
		if err := ValidateNodeAnnotations(annotations); err != nil {
			t.Fatal(err)
		}
	}
	for _, annotations := range []map[string]string{
		{"bad key": "text"}, {"rlark.io/city": "text"}, {"node.kubernetes.io/note": "text"},
		{"k8s.io/note": "text"}, {"huge": strings.Repeat("x", NodeAnnotationsBudget)},
		{"escaped": strings.Repeat("\n", NodeAnnotationsBudget/2)},
	} {
		if err := ValidateNodeAnnotations(annotations); err == nil {
			t.Fatal("accepted invalid annotation intent")
		}
	}
	if NodeAnnotationsRevision(nil) != NodeAnnotationsRevision(map[string]string{}) ||
		NodeAnnotationsRevision(map[string]string{"a": "1", "b": "2"}) != NodeAnnotationsRevision(map[string]string{"b": "2", "a": "1"}) {
		t.Fatal("revision is not canonical")
	}
}
