package node

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/go-logr/logr"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func discoveryTestCluster(namespace string) *v1alpha1.Cluster {
	labels := map[string]string{}
	if namespace == "scope" {
		labels["rlark.io/tenant-id"] = "tenant"
	}
	return &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-" + namespace, UID: "cluster-uid", Labels: labels}, Spec: v1alpha1.ClusterSpec{AgentNamespace: namespace}}
}

func TestDiscoveryDoesNotImportNativeIdentityOrDescriptions(t *testing.T) {
	r := &pushNodeReconciler{c: &Controller{Controller: base.Controller{AgentType: "kubernetes", ManagementNamespace: "scope"}}}
	native := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", Labels: map[string]string{
		nodeEnabledLabel: "true", "rlark.io/tenant-id": "attacker", "rlark.io/cluster-id": "other", "rlark.io/agent-type": "raw", "rlark.io/city": "native", "example.com/pool": "native",
	}, Annotations: map[string]string{"rlark.io/city": "native", nodeLabelsOwnerAnnotation: "private", nodeAnnotationsOwnerAnnotation: "private"}}}
	got := r.buildRLarkNodeFromK8sNode(native, nil)
	if !maps.Equal(got.Labels, map[string]string{nodeEnabledLabel: "true", v1alpha1.LabelAgentType: "kubernetes"}) {
		t.Fatalf("imported foreign metadata: %#v", got.Labels)
	}
	if !maps.Equal(got.Status.ObservedNodeLabels, native.Labels) || len(got.Annotations) != 0 || len(got.Status.ObservedNodeAnnotations) != 1 {
		t.Fatalf("observation was mixed or private records exposed: %#v", got)
	}
}

func TestDiscoveryReplacesObservationsWithoutChangingOtherMaps(t *testing.T) {
	ctx := context.Background()
	scheme := newTestScheme(t)
	current := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "management", Labels: map[string]string{"rlark.io/tenant-id": "tenant", "rlark.io/cluster-id": "cluster", "rlark.io/city": "legacy"}, Annotations: map[string]string{"rlark.io/city": "", nodeStaleSinceAnnotation: "old"}}, Spec: v1alpha1.NodeSpec{NodeLabels: map[string]string{"example.com/pool": "desired"}}, Status: v1alpha1.NodeStatus{ObservedNodeLabels: map[string]string{"gone": "old"}, ObservedNodeAnnotations: map[string]string{"gone": "old"}}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1alpha1.Node{}).WithObjects(current, discoveryTestCluster("scope")).Build()
	r := &pushNodeReconciler{c: &Controller{Controller: base.Controller{ManagementClient: management}}}
	desired := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", Labels: map[string]string{nodeEnabledLabel: "true", v1alpha1.LabelAgentType: "kubernetes", "rlark.io/tenant-id": "attacker"}}, Status: v1alpha1.NodeStatus{ObservedNodeLabels: map[string]string{}, ObservedNodeAnnotations: map[string]string{}}}
	for i := 0; i < 2; i++ {
		if _, err := r.updateManagementNode(ctx, logr.Discard(), desired, false); err != nil {
			t.Fatal(err)
		}
	}
	var got v1alpha1.Node
	if err := management.Get(ctx, client.ObjectKeyFromObject(current), &got); err != nil {
		t.Fatal(err)
	}
	if got.Labels["rlark.io/tenant-id"] != "tenant" || got.Labels["rlark.io/city"] != "legacy" || !maps.Equal(got.Spec.NodeLabels, current.Spec.NodeLabels) {
		t.Fatalf("another writer was changed: %#v", got)
	}
	if value, exists := got.Annotations["rlark.io/city"]; !exists || value != "" {
		t.Fatal("clear was lost")
	}
	if _, exists := got.Annotations[nodeStaleSinceAnnotation]; exists {
		t.Fatal("recovery did not clear own marker")
	}
	if len(got.Status.ObservedNodeLabels) != 0 || len(got.Status.ObservedNodeAnnotations) != 0 {
		t.Fatalf("removed observation retained: %#v", got.Status)
	}
}

type fencedCleanupClient struct {
	client.Client
	patchError  error
	patches     int
	deletes     int
	deleteError error
}

func (c *fencedCleanupClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	c.patches++
	data, err := patch.Data(obj)
	if err != nil {
		return err
	}
	var body struct {
		Metadata struct {
			UID             string `json:"uid"`
			ResourceVersion string `json:"resourceVersion"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return err
	}
	if body.Metadata.UID != string(obj.GetUID()) || body.Metadata.ResourceVersion != obj.GetResourceVersion() {
		return errors.New("missing marker preconditions")
	}
	if c.patchError != nil {
		return c.patchError
	}
	return c.Client.Patch(ctx, obj, patch, opts...)
}
func (c *fencedCleanupClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	c.deletes++
	options := &client.DeleteOptions{}
	for _, opt := range opts {
		opt.ApplyToDelete(options)
	}
	if options.Preconditions == nil || options.Preconditions.UID == nil || options.Preconditions.ResourceVersion == nil || *options.Preconditions.UID != obj.GetUID() || *options.Preconditions.ResourceVersion != obj.GetResourceVersion() {
		return errors.New("missing deletion preconditions")
	}
	if c.deleteError != nil {
		return c.deleteError
	}
	return c.Client.Delete(ctx, obj, opts...)
}

func TestCleanupConflictIsRetryableAndKeepsOtherAnnotations(t *testing.T) {
	ctx := context.Background()
	scheme := newTestScheme(t)
	node := managementNode("node", v1alpha1.NodeOnline)
	node.UID = "management"
	node.Annotations = map[string]string{"rlark.io/city": ""}
	management := &fencedCleanupClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1alpha1.Node{}).WithObjects(node).Build(), patchError: apierrors.NewConflict(v1alpha1.Resource("nodes"), node.Name, errors.New("concurrent edit"))}
	local := fake.NewClientBuilder().WithScheme(scheme).Build()
	s, now := newTestSweeper(t, management, local)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	assertNodeStaleSince(t, management, "node", false)
	management.patchError = nil
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	assertNodeStaleSince(t, management, "node", true)
	advance(now, nodeMissingConfirmationWindow+time.Second)
	management.deleteError = apierrors.NewConflict(v1alpha1.Resource("nodes"), node.Name, errors.New("changed after recheck"))
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	assertNodeExistsInNamespace(t, management, "node", "cluster-a")
	management.deleteError = nil
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	assertNodeMissing(t, management, "node")
	if management.patches != 2 || management.deletes != 2 {
		t.Fatalf("failure was not recoverable: patches=%d deletes=%d", management.patches, management.deletes)
	}
}

func TestCleanupNeverDeletesRecreatedNativeInstance(t *testing.T) {
	ctx := context.Background()
	scheme := newTestScheme(t)
	node := managementNode("node", v1alpha1.NodeOnline)
	node.UID = types.UID("management")
	node.Annotations = map[string]string{nodeStaleSinceAnnotation: time.Now().Add(-time.Hour).Format(time.RFC3339Nano)}
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(node).Build()
	local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "replacement"}}).Build()
	s, _ := newTestSweeper(t, management, local)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	assertNodeExistsInNamespace(t, management, "node", "cluster-a")
	if _, stale, err := s.currentlyStale(ctx, node); err != nil || stale {
		t.Fatalf("replacement considered stale: %t %v", stale, err)
	}
}
