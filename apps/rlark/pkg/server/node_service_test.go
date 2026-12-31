package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestNodeServiceCredentialHasNoWidePermission(t *testing.T) {
	s := &Server{}
	kind, meta, err := s.certificateIdentity(security.CertificateIssue{Profile: apis.NodeServiceRole, Node: &security.NodeCertificate{ClusterID: "lab", NodeID: "machine", Runtime: "Docker"}})
	require.NoError(t, err)
	require.Equal(t, "x509", kind)
	require.Empty(t, meta[apis.MetaKubernetesImpersonation])
	require.Empty(t, meta[apis.MetaRemoteDialerClientID])
	_, err = apis.NodeIdentityFromMetadata(meta)
	require.NoError(t, err)
}

func TestNodeServiceTwoNodesAndSessionIsolation(t *testing.T) {
	ctx := context.Background()
	management := clientset.NewSimpleClientset()
	management.PrependReactor("create", "clusters", func(action k8stesting.Action) (bool, runtime.Object, error) {
		cluster := action.(k8stesting.CreateAction).GetObject().(*v1alpha1.Cluster)
		cluster.UID = "cluster-uid"
		return false, nil, nil
	})
	management.PrependReactor("create", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		node := action.(k8stesting.CreateAction).GetObject().(*v1alpha1.Node)
		node.UID = "uid-" + types.UID(node.Spec.Identity.ID)
		node.Generation = 1
		node.ResourceVersion = "1"
		return false, nil, nil
	})
	kube := fake.NewSimpleClientset()
	s := &Server{rlarkClient: management, kubeClient: kube}
	meta := func(id string) map[string]string {
		return map[string]string{apis.MetaCertRole: apis.NodeServiceRole, apis.MetaAgentID: "lab", apis.MetaNodeID: id, apis.MetaNodeRuntime: "Raw", apis.MetaNodeTenantID: tenant.DefaultID}
	}
	request := func(identity map[string]string, token string, body any, handler gin.HandlerFunc) *httptest.ResponseRecorder {
		refreshNodeScopeTestCache(t, s)
		data, err := json.Marshal(body)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/agent/node/session", bytes.NewReader(data))
		c.Request.Header.Set(apis.NodeSessionHeader, token)
		c.Set(ContextKeyCertMeta, identity)
		handler(c)
		c.Writer.WriteHeaderNow()
		return w
	}
	tokenA, tokenB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, tc := range []struct{ id, token string }{{"a", tokenA}, {"b", tokenB}} {
		w := request(meta(tc.id), "", apis.NodeSessionRequest{InstanceID: tc.token}, s.handleNodeSession)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	nodes, err := management.RlinfV1alpha1().Nodes("rlark-lab").List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, nodes.Items, 2)
	// Fake clients do not assign UIDs; assign them before testing UID fencing.
	for j := range nodes.Items {
		node := &nodes.Items[j]
		node.UID = "uid-" + types.UID(node.Spec.Identity.ID)
		node.Generation = 1
		_, err = management.RlinfV1alpha1().Nodes(node.Namespace).Update(ctx, node, metav1.UpdateOptions{})
		require.NoError(t, err)
		lease, err := kube.CoordinationV1().Leases(node.Namespace).Get(ctx, "node-heartbeat-"+node.Name, metav1.GetOptions{})
		require.NoError(t, err)
		lease.OwnerReferences[0].UID = node.UID
		_, err = kube.CoordinationV1().Leases(node.Namespace).Update(ctx, lease, metav1.UpdateOptions{})
		require.NoError(t, err)
	}
	require.Equal(t, http.StatusConflict, request(meta("a"), "", apis.NodeSessionRequest{InstanceID: tokenB}, s.handleNodeSession).Code)
	require.Equal(t, http.StatusUnauthorized, request(meta("b"), tokenA, nil, s.handleNodeDesired).Code)
	require.Equal(t, http.StatusNoContent, request(meta("a"), tokenA, nil, s.handleNodeHeartbeat).Code)
	report := apis.NodeObservation{UID: "uid-a", Generation: 1, Sequence: 1, Service: v1alpha1.NodeAgentService{Healthy: true, Reason: "ManagementServiceRunning"}, Backend: v1alpha1.NodeBackendObservation{Type: v1alpha1.AgentTypeRaw, State: "NotConfigured", Reason: "BackendNotConfigured"}, Labels: map[string]string{}}
	require.Equal(t, http.StatusNoContent, request(meta("a"), tokenA, report, s.handleNodeObservation).Code)
	current, err := management.RlinfV1alpha1().Nodes("rlark-lab").Get(ctx, nodeServiceName("a"), metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, nodeSessionDigest(tokenA), current.Status.NodeServiceSessionID)
	require.Equal(t, tenant.DefaultID, current.Spec.Identity.Tenant)
	// Missing local observation preserves prior labels, while complete owned
	// subtrees replace omitted fields instead of retaining stale versions.
	report.Sequence = 2
	report.Backend.State = "Available"
	report.Backend.Version = "engine-v1"
	report.Labels = map[string]string{"team": "old"}
	report.Annotations = map[string]string{"note": "old\ntext"}
	require.Equal(t, http.StatusNoContent, request(meta("a"), tokenA, report, s.handleNodeObservation).Code)
	report.Sequence = 3
	report.Backend.State = "Unavailable"
	report.Backend.Version = ""
	report.Labels = nil
	report.Annotations = nil
	require.Equal(t, http.StatusNoContent, request(meta("a"), tokenA, report, s.handleNodeObservation).Code)
	current, err = management.RlinfV1alpha1().Nodes("rlark-lab").Get(ctx, current.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "old", current.Status.ObservedNodeLabels["team"])
	require.Equal(t, "old\ntext", current.Status.ObservedNodeAnnotations["note"])
	require.Empty(t, current.Status.BackendObservation.Version)
	// A Node update arriving between read and publication must fail the JSON
	// patch precondition. This tests the patch contract, not API-server CAS.
	intercepted := false
	management.PrependReactor("patch", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchAction)
		if intercepted || patch.GetPatchType() != types.JSONPatchType {
			return false, nil, nil
		}
		intercepted = true
		object, getErr := management.Tracker().Get(v1alpha1.GroupVersion.WithResource("nodes"), "rlark-lab", current.Name)
		require.NoError(t, getErr)
		latest := object.(*v1alpha1.Node)
		latest.ResourceVersion = "2"
		require.NoError(t, management.Tracker().Update(v1alpha1.GroupVersion.WithResource("nodes"), latest, latest.Namespace))
		return false, nil, nil
	})
	report.Sequence = 4
	report.Labels = map[string]string{"team": "stale"}
	require.Equal(t, http.StatusConflict, request(meta("a"), tokenA, report, s.handleNodeObservation).Code)
	require.Equal(t, http.StatusNoContent, request(meta("a"), tokenA, nil, s.handleNodeSessionEnd).Code)
	require.Equal(t, http.StatusOK, request(meta("a"), "", apis.NodeSessionRequest{InstanceID: tokenB}, s.handleNodeSession).Code)
	current, err = management.RlinfV1alpha1().Nodes("rlark-lab").Get(ctx, current.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, nodeSessionDigest(tokenB), current.Status.NodeServiceSessionID)
	require.Nil(t, current.Status.AgentService)
	require.Nil(t, current.Status.BackendObservation)
	require.Equal(t, http.StatusUnauthorized, request(meta("a"), tokenA, nil, s.handleNodeSessionEnd).Code)
	require.Equal(t, http.StatusUnauthorized, request(meta("a"), tokenA, report, s.handleNodeObservation).Code)
	accounts, err := kube.CoreV1().ServiceAccounts("rlark-lab").List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, accounts.Items, "service access must not create wide Agent permissions")
	cluster, err := management.RlinfV1alpha1().Clusters().Get(ctx, "rlark-lab", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, v1alpha1.ClusterManagementModeNodeOnly, cluster.Spec.ManagementMode)
	cluster.Spec.ManagementMode = v1alpha1.ClusterManagementModeClusterAgent
	_, err = management.RlinfV1alpha1().Clusters().Update(ctx, cluster, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, request(meta("a"), tokenB, nil, s.handleNodeHeartbeat).Code)
	require.Equal(t, http.StatusForbidden, request(meta("a"), "", apis.NodeSessionRequest{InstanceID: tokenB}, s.handleNodeSession).Code)
	cluster.Spec.ManagementMode = v1alpha1.ClusterManagementModeNodeOnly
	_, err = management.RlinfV1alpha1().Clusters().Update(ctx, cluster, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, request(meta("a"), tokenB, nil, s.handleNodeHeartbeat).Code)
	cluster.Spec.Delisted = true
	_, err = management.RlinfV1alpha1().Clusters().Update(ctx, cluster, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, request(meta("a"), tokenB, nil, s.handleNodeDesired).Code)
	require.Equal(t, http.StatusForbidden, request(meta("a"), tokenB, nil, s.handleNodeHeartbeat).Code)
	cluster.Spec.Delisted = false
	cluster.UID = "replacement-cluster"
	_, err = management.RlinfV1alpha1().Clusters().Update(ctx, cluster, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, request(meta("a"), tokenB, nil, s.handleNodeDesired).Code)
	require.Equal(t, http.StatusConflict, request(meta("a"), "", apis.NodeSessionRequest{InstanceID: tokenB}, s.handleNodeSession).Code)
}

func TestNodeServiceSessionFreshness(t *testing.T) {
	now := time.Now()
	holder := "holder"
	stamp := metav1.NewMicroTime(now.Add(-10 * time.Second))
	lease := &coordinationv1.Lease{Spec: coordinationv1.LeaseSpec{HolderIdentity: &holder, RenewTime: &stamp}}
	require.True(t, nodeSessionActive(lease, now))
	require.False(t, nodeSessionActive(lease, now.Add(time.Minute)))
	stamp = metav1.NewMicroTime(now.Add(time.Minute))
	require.False(t, nodeSessionActive(lease, now))
	require.NotEqual(t, nodeServiceName("machine-a"), nodeServiceName("machine-b"))
}

func TestNodeServiceScopeRejectsAmbiguousForeignAndDelistedClusters(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mutate    func(*v1alpha1.Cluster)
		duplicate bool
		allowed   bool
	}{
		{name: "unique-legacy-name", allowed: true},
		{name: "omitted-mode-is-kubernetes", mutate: func(c *v1alpha1.Cluster) { c.Spec.ManagementMode = "" }},
		{name: "unified-mode", mutate: func(c *v1alpha1.Cluster) { c.Spec.ManagementMode = v1alpha1.ClusterManagementModeClusterAgent }},
		{name: "foreign-tenant", mutate: func(c *v1alpha1.Cluster) { tenant.SetIdentity(c, "other", "", "") }},
		{name: "delisted", mutate: func(c *v1alpha1.Cluster) { c.Spec.Delisted = true }},
		{name: "deleting", mutate: func(c *v1alpha1.Cluster) { now := metav1.Now(); c.DeletionTimestamp = &now }},
		{name: "ambiguous", duplicate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "legacy-name", UID: "scope"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "rlark-lab", ManagementMode: v1alpha1.ClusterManagementModeNodeOnly}}
			if tc.mutate != nil {
				tc.mutate(cluster)
			}
			objects := []runtime.Object{cluster}
			if tc.duplicate {
				other := cluster.DeepCopy()
				other.Name = "other"
				objects = append(objects, other)
			}
			s := &Server{rlarkClient: clientset.NewSimpleClientset(objects...)}
			refreshNodeScopeTestCache(t, s)
			scope, err := s.nodeServiceScope(context.Background(), apis.NodeServiceIdentity{ClusterID: "lab", NodeID: "machine", Runtime: v1alpha1.AgentTypeRaw, TenantID: tenant.DefaultID}, false)
			if tc.allowed {
				require.NoError(t, err)
				require.Equal(t, "legacy-name", scope.Name)
			} else {
				require.Error(t, err)
				require.Nil(t, scope)
			}
		})
	}
}

func TestNodeServiceDoesNotAdoptOwnerlessOrForeignNode(t *testing.T) {
	i := apis.NodeServiceIdentity{ClusterID: "lab", NodeID: "machine", Runtime: v1alpha1.AgentTypeRaw, TenantID: tenant.DefaultID}
	scope := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "scope", UID: "scope-uid"}}
	node := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "node-uid"}, Spec: v1alpha1.NodeSpec{Identity: v1alpha1.NodeIdentity{ID: i.NodeID}, Runtime: v1alpha1.NodeRuntimeReference{Type: i.Runtime}}}
	require.False(t, nodeServiceOwnedBy(node, scope, i))
	node.OwnerReferences = []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Cluster", Name: scope.Name, UID: scope.UID}}
	require.True(t, nodeServiceOwnedBy(node, scope, i))
	tenant.SetIdentity(node, "other", "", "")
	require.False(t, nodeServiceOwnedBy(node, scope, i))
	tenant.SetIdentity(node, tenant.DefaultID, "", "")
	node.OwnerReferences[0].UID = "recreated-scope"
	require.False(t, nodeServiceOwnedBy(node, scope, i))
}
