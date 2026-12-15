package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAnnotationsRelayBoundariesAndConditionalPatch(t *testing.T) {
	for _, tc := range []struct {
		name, body, setup string
		want              int
	}{
		{"set empty delete", `{"annotations":{"example.com/note":"hello\nworld","empty":"","remove":null}}`, "", 200},
		{"reserved delete", `{"annotations":{"rlark.io/node-annotations-owner":null}}`, "", 400},
		{"skip sync", `{"annotations":{"skip-sync":null}}`, "", 400},
		{"invalid key", `{"annotations":{"bad key":"x"}}`, "", 400},
		{"non-string", `{"annotations":{"note":true}}`, "", 400},
		{"mixed fields", `{"annotations":{"note":"x"},"labels":{"pool":"x"}}`, "", 400},
		{"empty", `{"annotations":{}}`, "", 400},
		{"desired owner", `{"annotations":{"note":null}}`, "desired", 409},
		{"pending release", `{"annotations":{"note":null}}`, "owner", 409},
		{"released", `{"annotations":{"note":"x"}}`, "released", 200},
		{"corrupt owner", `{"annotations":{"note":"x"}}`, "corrupt", 409},
		{"corrupt labels owner", `{"annotations":{"note":"x"}}`, "corrupt labels", 409},
		{"replacement", `{"annotations":{"note":"x"}}`, "replacement", 409},
		{"changed intent", `{"annotations":{"note":"x"}}`, "changed", 409},
		{"backend conflict", `{"annotations":{"note":"x"}}`, "conflict", 409},
		{"native size failure", `{"annotations":{"note":"x"}}`, "size", 422},
		{"budget", `{"annotations":{"note":"` + strings.Repeat("x", 33<<10) + `"}}`, "", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client := nodeLabelsClusterFixture("cluster", "rlark-agent-a")
			node, err := client.RlinfV1alpha1().Nodes("rlark-agent-a").Get(ctx, "node-a", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			native := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", UID: "backend-uid", ResourceVersion: "42", Annotations: map[string]string{"external": "keep"}}}
			switch tc.setup {
			case "desired":
				node.Spec.NodeAnnotations = map[string]string{"note": "owned"}
			case "owner":
				native.Annotations[nodemetadata.AnnotationsOwner] = `{"version":1,"namespace":"rlark-agent-a","nodeUID":"management-uid","backendUID":"backend-uid","annotations":{"note":"owned"}}`
			case "released":
				native.Annotations[nodemetadata.AnnotationsOwner] = `{"version":1,"namespace":"rlark-agent-a","nodeUID":"management-uid","backendUID":"backend-uid","annotations":{}}`
			case "corrupt":
				native.Annotations[nodemetadata.AnnotationsOwner] = "bad"
			case "corrupt labels":
				native.Annotations[nodemetadata.LabelsOwner] = "bad"
			case "replacement":
				native.UID = "replacement"
			}
			if _, err := client.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, node, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			var writes atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPatch {
					writes.Add(1)
					var patch struct {
						Metadata struct {
							UID         string         `json:"uid"`
							Version     string         `json:"resourceVersion"`
							Annotations map[string]any `json:"annotations"`
							Labels      map[string]any `json:"labels"`
						} `json:"metadata"`
					}
					if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
						t.Error(err)
					}
					var expected struct {
						Annotations map[string]any `json:"annotations"`
					}
					if err := json.Unmarshal([]byte(tc.body), &expected); err != nil {
						t.Error(err)
					}
					if patch.Metadata.UID != "backend-uid" || patch.Metadata.Version != "42" || patch.Metadata.Labels != nil || !reflect.DeepEqual(patch.Metadata.Annotations, expected.Annotations) {
						t.Errorf("unsafe patch=%+v", patch)
					}
					if tc.setup == "conflict" || tc.setup == "size" {
						w.WriteHeader(tc.want)
						if err := json.NewEncoder(w).Encode(metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status"}, Code: int32(tc.want)}); err != nil {
							t.Error(err)
						}
						return
					}
				} else if tc.setup == "changed" {
					current := node.DeepCopy()
					current.Spec.NodeAnnotations = map[string]string{"note": "continuous"}
					if _, err := client.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, current, metav1.UpdateOptions{}); err != nil {
						t.Error(err)
					}
				}
				if err := json.NewEncoder(w).Encode(native); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			g := &Gateway{kubeClient: client, accessors: registerAccessors(client), serverTransport: server.Client().Transport.(*http.Transport), config: Config{ServerAddress: server.URL}, users: stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{tenant.DefaultID}}}, tenants: tenant.StaticProvider{}}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPatch, "/nodes/node-a/patch-annotations?namespace=rlark-agent-a", strings.NewReader(tc.body))
			c.Params = gin.Params{{Key: "name", Value: "node-a"}}
			c.Set(authSubjectKey, "user")
			g.patchNodeAnnotationsRelay(c)
			wantWrites := int32(0)
			if tc.want == 200 || tc.setup == "conflict" || tc.setup == "size" {
				wantWrites = 1
			}
			if w.Code != tc.want || writes.Load() != wantWrites {
				t.Fatalf("status=%d writes=%d body=%s", w.Code, writes.Load(), w.Body.String())
			}
			current, err := client.RlinfV1alpha1().Nodes(node.Namespace).Get(ctx, node.Name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.setup != "changed" && !reflect.DeepEqual(current, node) {
				t.Fatal("relay modified management Node")
			}
		})
	}
}
