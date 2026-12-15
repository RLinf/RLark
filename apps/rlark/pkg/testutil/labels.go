// Package testutil holds assertions shared by tests in several packages.
package testutil

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// LongName returns a name built from prefix that is still a valid object name
// but no longer fits in a label value. It is the shape that broke every
// name-derived label: the API server accepts the parent, then rejects every
// child that copies the parent's name into a label.
func LongName(t *testing.T, prefix string) string {
	t.Helper()

	name := prefix + "-" + strings.Repeat("a", validation.LabelValueMaxLength)
	if errs := validation.IsValidLabelValue(name); len(errs) == 0 {
		t.Fatalf("long name %q still fits in a label value", name)
	}
	if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
		t.Fatalf("long name %q is not a valid object name: %v", name, errs)
	}
	return name
}

// RequireValidLabels fails the test if any label on obj would be rejected by the
// API server. Controller tests built on the controller-runtime fake client need
// it because that client stores labels without validating them, so a value that
// production would never be able to write still round-trips in a test.
func RequireValidLabels(t *testing.T, obj metav1.Object) {
	t.Helper()

	for key, value := range obj.GetLabels() {
		if errs := validation.IsQualifiedName(key); len(errs) > 0 {
			t.Errorf("label key %q on %s would be rejected by the API server: %v", key, obj.GetName(), errs)
		}
		if errs := validation.IsValidLabelValue(value); len(errs) > 0 {
			t.Errorf("label %s=%q on %s would be rejected by the API server: %v", key, value, obj.GetName(), errs)
		}
	}
}
