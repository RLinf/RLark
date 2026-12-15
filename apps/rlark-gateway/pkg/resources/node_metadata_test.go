package resources

import (
	"context"
	"encoding/json"
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestNodeMetadataWritesPreserveSystemFieldsAndCallerVersion(t *testing.T) {
	current := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "uid", ResourceVersion: "42", Labels: map[string]string{"rlark.io/agent-type": "kubernetes"}, Annotations: map[string]string{"rlark.io/stale-since": "legacy", "rlark.io/city": "old"}}}
	for _, body := range []string{
		`{"metadata":{"name":"node","labels":{"rlark.io/agent-type":"raw"}}}`,
		`{"metadata":{"name":"node"}}`,
		`{"metadata":{"name":"node","labels":{"rlark.io/agent-type":"kubernetes"},"annotations":{"skip-sync":"false"}}}`,
	} {
		if _, err := DecodeUpdate[v1alpha1.Node]([]byte(body), current); !apierrors.IsInvalid(err) {
			t.Fatalf("protected mutation: %s: %v", body, err)
		}
	}
	for _, edit := range []func(*v1alpha1.Node){func(n *v1alpha1.Node) { n.UID = "old" }, func(n *v1alpha1.Node) { n.ResourceVersion = "41" }} {
		next := current.DeepCopy()
		edit(next)
		body, err := json.Marshal(next)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeUpdate[v1alpha1.Node](body, current); !apierrors.IsConflict(err) {
			t.Fatalf("stale precondition not refused: %v", err)
		}
	}
	next := current.DeepCopy()
	next.Annotations["rlark.io/city"] = ""
	body, err := json.Marshal(next)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeUpdate[v1alpha1.Node](body, current)
	if err != nil || got.Annotations["rlark.io/stale-since"] != "legacy" || got.UID != "uid" || got.ResourceVersion != "42" {
		t.Fatalf("valid description edit: got=%#v err=%v", got, err)
	}
}

func TestNodePatchBindsValidationToReadAndRejectsMapDeletion(t *testing.T) {
	current := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "uid", ResourceVersion: "42", Labels: map[string]string{"rlark.io/agent-type": "kubernetes"}, Annotations: map[string]string{"rlark.io/city": "old", "rlark.io/stale-since": "marker"}}}
	writes := 0
	c := Client[v1alpha1.Node]{
		Get: func(context.Context, string, string, metav1.GetOptions) (*v1alpha1.Node, error) {
			return current.DeepCopy(), nil
		},
		Patch: func(_ context.Context, _, _ string, typ types.PatchType, data []byte, _ metav1.PatchOptions, _ ...string) (*v1alpha1.Node, error) {
			writes++
			var patch struct {
				Metadata struct {
					UID             string         `json:"uid"`
					ResourceVersion string         `json:"resourceVersion"`
					Annotations     map[string]any `json:"annotations"`
				} `json:"metadata"`
			}
			if err := json.Unmarshal(data, &patch); err != nil {
				t.Fatal(err)
			}
			if typ != types.MergePatchType || patch.Metadata.UID != "uid" || patch.Metadata.ResourceVersion != "42" {
				t.Fatalf("unfenced patch: %s", data)
			}
			if value, exists := patch.Metadata.Annotations["rlark.io/city"]; !exists || value != "" {
				t.Fatalf("clear lost its empty value: %s", data)
			}
			return current, nil
		},
	}.Accessor()
	for _, body := range []string{`{"metadata":{"annotations":null}}`, `{"metadata":{"labels":null}}`, `{"metadata":{"annotations":{"rlark.io/stale-since":null}}}`} {
		if _, err := c.Patch(context.Background(), "scope", "node", []byte(body)); !apierrors.IsInvalid(err) || writes != 0 {
			t.Fatalf("unsafe patch: %s err=%v writes=%d", body, err, writes)
		}
	}
	if _, err := c.Patch(context.Background(), "scope", "node", []byte(`{"metadata":{"resourceVersion":"41"}}`)); !apierrors.IsConflict(err) {
		t.Fatalf("stale patch: %v", err)
	}
	if _, err := c.Patch(context.Background(), "scope", "node", []byte(`{"metadata":{"annotations":{"rlark.io/city":""}}}`)); err != nil || writes != 1 {
		t.Fatalf("valid patch: %v writes=%d", err, writes)
	}
}

func TestNodeCreateRejectsSystemMetadataAndFeedback(t *testing.T) {
	for _, body := range []string{`{"metadata":{"labels":{"rlark.io/agent-type":"raw"}}}`, `{"metadata":{"annotations":{"rlark.io/stale-since":"now"}}}`, `{"status":{"observedNodeLabels":{"fake":"true"}}}`} {
		if _, err := DecodeCreate[v1alpha1.Node]([]byte(body)); !apierrors.IsInvalid(err) {
			t.Fatalf("untrusted creation accepted: %s: %v", body, err)
		}
	}
	// Authenticated creation stamps these two keys; arbitrary system fields are not allowed.
	if _, err := DecodeCreate[v1alpha1.Node]([]byte(`{"metadata":{"labels":{"rlark.io/tenant-id":"tenant"},"annotations":{"rlark.io/created-by":"user","rlark.io/city":""}}}`)); err != nil {
		t.Fatal(err)
	}
}
