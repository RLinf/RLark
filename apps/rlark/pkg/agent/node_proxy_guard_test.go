package agent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	managementfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
)

func TestNativeNodeProxyRechecksOwnershipAndInstance(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		mutate     func(*v1alpha1.Node, *corev1.Node, *v1alpha1.Cluster)
		want       int
	}{
		{name: "business", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"pool":"new"}}}`, want: 200},
		{name: "annotations set empty delete", body: `{"metadata":{"uid":"backend","resourceVersion":"1","annotations":{"note":"hello\nworld","empty":"","remove":null}}}`, want: 200},
		{name: "annotations desired owner", body: `{"metadata":{"uid":"backend","resourceVersion":"1","annotations":{"note":null}}}`, mutate: func(n *v1alpha1.Node, _ *corev1.Node, _ *v1alpha1.Cluster) {
			n.Spec.NodeAnnotations = map[string]string{"note": "owned"}
		}, want: 409},
		{name: "annotations pending release", body: `{"metadata":{"uid":"backend","resourceVersion":"1","annotations":{"note":null}}}`, mutate: func(_ *v1alpha1.Node, n *corev1.Node, _ *v1alpha1.Cluster) {
			n.Annotations = map[string]string{nodemetadata.AnnotationsOwner: `{"version":1,"namespace":"scope","nodeUID":"management","backendUID":"backend","annotations":{"note":"old"}}`}
		}, want: 409},
		{name: "annotations reserved", body: `{"metadata":{"uid":"backend","resourceVersion":"1","annotations":{"rlark.io/node-annotations-owner":null}}}`, want: 400},
		{name: "annotations wrong type", body: `{"metadata":{"uid":"backend","resourceVersion":"1","annotations":{"note":true}}}`, want: 400},
		{name: "annotations empty", body: `{"metadata":{"uid":"backend","resourceVersion":"1","annotations":{}}}`, want: 400},
		{name: "whole annotation map deletion", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"pool":"new"},"annotations":null}}`, want: 400},
		{name: "whole label map deletion", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":null,"annotations":{"note":"new"}}}`, want: 400},
		{name: "annotations stale version", body: `{"metadata":{"uid":"backend","resourceVersion":"old","annotations":{"note":"new"}}}`, want: 409},
		{name: "desired ownership", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"pool":"new"}}}`, mutate: func(n *v1alpha1.Node, _ *corev1.Node, _ *v1alpha1.Cluster) {
			n.Spec.NodeLabels = map[string]string{"pool": "new"}
		}, want: 409},
		{name: "pending release", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"pool":"new"}}}`, mutate: func(_ *v1alpha1.Node, n *corev1.Node, _ *v1alpha1.Cluster) {
			n.Annotations = map[string]string{nodemetadata.LabelsOwner: `{"version":1,"namespace":"scope","nodeUID":"management","backendUID":"backend","labels":{"pool":"old"}}`}
		}, want: 409},
		{name: "corrupt annotation owner", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"pool":"new"}}}`, mutate: func(_ *v1alpha1.Node, n *corev1.Node, _ *v1alpha1.Cluster) {
			n.Annotations = map[string]string{nodemetadata.AnnotationsOwner: "bad"}
		}, want: 409},
		{name: "replacement", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"pool":"new"}}}`, mutate: func(_ *v1alpha1.Node, n *corev1.Node, _ *v1alpha1.Cluster) { n.UID = "replacement" }, want: 409},
		{name: "stale observation", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"pool":"new"}}}`, mutate: func(n *v1alpha1.Node, _ *corev1.Node, _ *v1alpha1.Cluster) { n.Status.KubernetesNodeUID = "old" }, want: 409},
		{name: "tenant", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"pool":"new"}}}`, mutate: func(n *v1alpha1.Node, _ *corev1.Node, _ *v1alpha1.Cluster) {
			n.Labels = map[string]string{"rlark.io/tenant-id": "foreign"}
		}, want: 409},
		{name: "reserved", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"rlark.io/city":"new"}}}`, want: 400},
		{name: "unmanage uncordoned", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"rlark.io/enabled":null}}}`, want: 409},
		{name: "unmanage cordoned", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"rlark.io/enabled":null}}}`, mutate: func(n *v1alpha1.Node, _ *corev1.Node, _ *v1alpha1.Cluster) { n.Spec.Unschedulable = true }, want: 200},
		{name: "extra field", body: `{"metadata":{"uid":"backend","resourceVersion":"1","labels":{"pool":"new"},"annotations":{"note":"new"}}}`, want: 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "management", ResourceVersion: "1"}, Status: v1alpha1.NodeStatus{KubernetesNodeUID: "backend"}}
			b := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", ResourceVersion: "1"}}
			cluster := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster", UID: "cluster", ResourceVersion: "1"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "scope"}}
			if tc.mutate != nil {
				tc.mutate(n, b, cluster)
			}
			a := &Agent{managementClient: managementfake.NewSimpleClientset(n, cluster), localKubeClient: kubernetesfake.NewSimpleClientset(b)}
			a.config.ClientConfig.ServerNamespace = "scope"
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPatch, "/api/v1/nodes/node", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/merge-patch+json")
			allowed := a.guardNativeNodeWrite(c)
			if allowed != (tc.want == 200) || w.Code != tc.want {
				t.Fatalf("allowed=%t status=%d body=%s", allowed, w.Code, w.Body.String())
			}
		})
	}
}
