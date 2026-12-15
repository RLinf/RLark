package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNodeRelayRejectsScopeInstanceAndOwnershipConflicts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*v1alpha1.Node, *corev1.Node)
	}{
		{"replacement backend", func(_ *v1alpha1.Node, n *corev1.Node) { n.UID = "replacement" }},
		{"no observed instance", func(n *v1alpha1.Node, _ *corev1.Node) { n.Status.KubernetesNodeUID = "" }},
		{"deleting management node", func(n *v1alpha1.Node, _ *corev1.Node) {
			now := metav1.Now()
			n.DeletionTimestamp = &now
			n.Finalizers = []string{"keep"}
		}},
		{"empty ownership record", func(_ *v1alpha1.Node, n *corev1.Node) { n.Annotations[nodemetadata.LabelsOwner] = "" }},
		{"foreign owner", func(_ *v1alpha1.Node, n *corev1.Node) {
			n.Annotations[nodemetadata.LabelsOwner] = `{"version":1,"namespace":"rlark-agent-a","nodeUID":"other","backendUID":"backend-uid","labels":{}}`
		}},
		{"pending release", func(_ *v1alpha1.Node, n *corev1.Node) {
			n.Annotations[nodemetadata.LabelsOwner] = `{"version":1,"namespace":"rlark-agent-a","nodeUID":"management-uid","backendUID":"backend-uid","labels":{"business":"old"}}`
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client := nodeLabelsClusterFixture("different-cluster-name", "rlark-agent-a")
			node, err := client.RlinfV1alpha1().Nodes("rlark-agent-a").Get(ctx, "node-a", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			native := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", UID: "backend-uid", ResourceVersion: "42", Annotations: map[string]string{}}}
			tc.change(node, native)
			if _, err := client.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, node, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			var writes atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPatch {
					writes.Add(1)
				}
				if err := json.NewEncoder(w).Encode(native); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			g := &Gateway{kubeClient: client, accessors: registerAccessors(client), serverTransport: server.Client().Transport.(*http.Transport), config: Config{ServerAddress: server.URL}, users: stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{tenant.DefaultID}}}, tenants: tenant.StaticProvider{}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPatch, "/nodes/node-a/patch-labels?namespace=rlark-agent-a", strings.NewReader(`{"labels":{"business":null}}`))
			c.Params = gin.Params{{Key: "name", Value: "node-a"}}
			c.Set(authSubjectKey, "user")
			g.patchNodeLabelsRelay(c)
			if recorder.Code != http.StatusConflict || writes.Load() != 0 {
				t.Fatalf("unsafe relay: status=%d writes=%d body=%s", recorder.Code, writes.Load(), recorder.Body.String())
			}
		})
	}
}

func TestNodeRelayRejectsAmbiguousOrForeignClusterScope(t *testing.T) {
	for _, tc := range []string{"missing", "duplicate", "tenant", "node-only", "delisted"} {
		t.Run(tc, func(t *testing.T) {
			ctx := context.Background()
			client := nodeLabelsClusterFixture("cluster-name-is-not-namespace", "rlark-agent-a")
			node, err := client.RlinfV1alpha1().Nodes("rlark-agent-a").Get(ctx, "node-a", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			cluster, err := client.RlinfV1alpha1().Clusters().Get(ctx, "cluster-name-is-not-namespace", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "missing":
				cluster.Spec.AgentNamespace = "different"
			case "duplicate":
				second := cluster.DeepCopy()
				second.Name = "second"
				if _, err := client.RlinfV1alpha1().Clusters().Create(ctx, second, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			case "tenant":
				cluster.Labels[tenant.IDLabel] = "other"
			case "node-only":
				cluster.Spec.ManagementMode = v1alpha1.ClusterManagementModeNodeOnly
			case "delisted":
				cluster.Spec.Delisted = true
			}
			if _, err := client.RlinfV1alpha1().Clusters().Update(ctx, cluster, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, err := (&Gateway{kubeClient: client}).nodeRelayCluster(ctx, node); err == nil {
				t.Fatal("invalid scope accepted")
			}
		})
	}
}

func TestNodeRelayRechecksIntentAfterNativeRead(t *testing.T) {
	ctx := context.Background()
	client := nodeLabelsClusterFixture("different-name", "rlark-agent-a")
	var writes atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			writes.Add(1)
			return
		}
		node, err := client.RlinfV1alpha1().Nodes("rlark-agent-a").Get(ctx, "node-a", metav1.GetOptions{})
		if err != nil {
			t.Error(err)
			return
		}
		node.Spec.NodeLabels = map[string]string{"business": "continuous"}
		if _, err := client.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, node, metav1.UpdateOptions{}); err != nil {
			t.Error(err)
			return
		}
		if err := json.NewEncoder(w).Encode(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-a", UID: "backend-uid", ResourceVersion: "42"}}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	g := &Gateway{kubeClient: client, accessors: registerAccessors(client), serverTransport: server.Client().Transport.(*http.Transport), config: Config{ServerAddress: server.URL}, users: stubUserProvider{caller: &user{ID: "user", TenantIDs: []string{tenant.DefaultID}}}, tenants: tenant.StaticProvider{}}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPatch, "/nodes/node-a/patch-labels?namespace=rlark-agent-a", strings.NewReader(`{"labels":{"business":"single"}}`))
	c.Params = gin.Params{{Key: "name", Value: "node-a"}}
	c.Set(authSubjectKey, "user")
	g.patchNodeLabelsRelay(c)
	if recorder.Code != http.StatusConflict || writes.Load() != 0 {
		t.Fatalf("changed intent reached backend: %d %s", recorder.Code, recorder.Body.String())
	}
}
