package nodeplacement

import (
	"testing"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestUniversalPodEligibilityRequiresExecutionAndOwnership(t *testing.T) {
	now := time.Now()
	c := &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster", UID: "cluster"}, Spec: api.ClusterSpec{AgentNamespace: "scope", ManagementMode: api.ClusterManagementModeNodeOnly}}
	n := &api.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "node", OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Cluster", Name: c.Name, UID: c.UID}}}, Spec: api.NodeSpec{Identity: api.NodeIdentity{ID: "machine", Tenant: "tenant"}, Runtime: api.NodeRuntimeReference{Type: api.AgentTypeDocker}}}
	tenant.SetIdentity(n, "tenant", "", "")
	tenant.SetIdentity(c, "tenant", "", "")
	if UniversalPodEligible(n, c, now) == nil {
		t.Fatal("connected management node authorized execution")
	}
	n.Status.NodeServiceSessionID = "session"
	n.Status.AgentService = &api.NodeAgentService{ExecutionSupported: true, ExecutionReason: "UniversalPodDockerPreview", SessionID: "session", ReceivedAt: metav1.NewTime(now)}
	if err := UniversalPodEligible(n, c, now); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*api.Node, *api.Cluster){func(n *api.Node, _ *api.Cluster) { n.OwnerReferences = nil }, func(n *api.Node, _ *api.Cluster) { n.Status.AgentService.SessionID = "old" }, func(n *api.Node, _ *api.Cluster) {
		n.Status.AgentService.ReceivedAt = metav1.NewTime(now.Add(-time.Minute))
	}, func(_ *api.Node, c *api.Cluster) { c.Spec.ManagementMode = api.ClusterManagementModeClusterAgent }, func(_ *api.Node, c *api.Cluster) { c.Spec.Cordoned = true }} {
		copyN, copyC := n.DeepCopy(), c.DeepCopy()
		change(copyN, copyC)
		if UniversalPodEligible(copyN, copyC, now) == nil {
			t.Fatal("invalid scoped execution accepted")
		}
	}
}
