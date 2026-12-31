package server

import (
	"context"
	"fmt"
	"testing"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

type syncedClusterTestInformer struct{ cache.SharedIndexInformer }

func (syncedClusterTestInformer) HasSynced() bool { return true }

func refreshNodeScopeTestCache(t *testing.T, s *Server) {
	t.Helper()
	informer := cache.NewSharedIndexInformer(&cache.ListWatch{}, &v1alpha1.Cluster{}, 0, cache.Indexers{clusterAgentNamespaceIndex: clusterAgentNamespaceKeys})
	clusters, err := s.rlarkClient.RlinfV1alpha1().Clusters().List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	for i := range clusters.Items {
		require.NoError(t, informer.GetIndexer().Add(clusters.Items[i].DeepCopy()))
	}
	s.clusterInformer = syncedClusterTestInformer{informer}
}

func TestNodeScopeUsesIndexAndAuthoritativeGet(t *testing.T) {
	ctx := context.Background()
	cluster := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "business-name", UID: "cluster-uid"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "rlark-lab", ManagementMode: v1alpha1.ClusterManagementModeNodeOnly}}
	tenant.SetIdentity(cluster, tenant.DefaultID, "", "")
	client := clientset.NewSimpleClientset(cluster)
	s := &Server{rlarkClient: client}
	identity := apis.NodeServiceIdentity{ClusterID: "lab", NodeID: "machine", Runtime: v1alpha1.AgentTypeRaw, TenantID: tenant.DefaultID}
	_, err := s.nodeServiceScope(ctx, identity, false)
	require.Error(t, err)
	require.Empty(t, client.Actions())
	refreshNodeScopeTestCache(t, s)
	unsynced := s.clusterInformer.(syncedClusterTestInformer).SharedIndexInformer
	s.clusterInformer = unsynced
	client.ClearActions()
	_, err = s.nodeServiceScope(ctx, identity, false)
	require.Error(t, err)
	require.Empty(t, client.Actions())
	s.clusterInformer = syncedClusterTestInformer{unsynced}
	client.ClearActions()
	for i := 0; i < 600; i++ {
		_, err := s.nodeServiceScope(ctx, identity, false)
		require.NoError(t, err)
	}
	for _, action := range client.Actions() {
		require.Equal(t, "get", action.GetVerb())
	}
	require.Len(t, client.Actions(), 600)
	// A stale cache must not authorize current delist, tenant, mode or UID changes.
	for _, change := range []func(*v1alpha1.Cluster){
		func(c *v1alpha1.Cluster) { stamp := metav1.Now(); c.DeletionTimestamp = &stamp },
		func(c *v1alpha1.Cluster) { c.Spec.Delisted = true },
		func(c *v1alpha1.Cluster) { tenant.SetIdentity(c, "other", "", "") },
		func(c *v1alpha1.Cluster) { c.Spec.ManagementMode = v1alpha1.ClusterManagementModeClusterAgent },
		func(c *v1alpha1.Cluster) { c.UID = "replacement" },
		func(c *v1alpha1.Cluster) { c.Spec.AgentNamespace = "other" },
	} {
		updated := cluster.DeepCopy()
		change(updated)
		_, err := client.RlinfV1alpha1().Clusters().Update(ctx, updated, metav1.UpdateOptions{})
		require.NoError(t, err)
		_, err = s.nodeServiceScope(ctx, identity, false)
		require.Error(t, err)
	}
	_, err = client.RlinfV1alpha1().Clusters().Update(ctx, cluster, metav1.UpdateOptions{})
	require.NoError(t, err)
	_, err = s.nodeServiceScope(ctx, identity, false)
	require.NoError(t, err)
	// Returned API objects must not mutate the shared informer snapshot.
	resolved, err := s.nodeServiceScope(ctx, identity, false)
	require.NoError(t, err)
	resolved.Spec.Delisted = true
	cached, exists, err := s.clusterInformer.GetIndexer().GetByKey(cluster.Name)
	require.NoError(t, err)
	require.True(t, exists)
	require.False(t, cached.(*v1alpha1.Cluster).Spec.Delisted)
	duplicate := cluster.DeepCopy()
	duplicate.Name = "duplicate"
	duplicate.UID = "duplicate"
	require.NoError(t, s.clusterInformer.GetIndexer().Add(duplicate))
	_, err = s.nodeServiceScope(ctx, identity, false)
	require.Error(t, err)
	require.NoError(t, s.clusterInformer.GetIndexer().Delete(duplicate))
	require.NoError(t, s.clusterInformer.GetIndexer().Delete(cluster))
	client.ClearActions()
	_, err = s.nodeServiceScope(ctx, identity, false)
	require.Error(t, err)
	require.Empty(t, client.Actions(), "missing cache must not trigger a full List")
	require.NoError(t, s.clusterInformer.GetIndexer().Add(cluster.DeepCopy()))
	client.PrependReactor("get", "clusters", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, fmt.Errorf("management API unavailable")
	})
	_, err = s.nodeServiceScope(ctx, identity, false)
	require.ErrorContains(t, err, "management API unavailable")
	client.ReactionChain = client.ReactionChain[1:]
	_, err = s.nodeServiceScope(ctx, identity, false)
	require.NoError(t, err)
}

func TestNodeScopeEnrollmentPagination(t *testing.T) {
	client := clientset.NewSimpleClientset()
	calls := 0
	client.PrependReactor("list", "clusters", func(action k8stesting.Action) (bool, runtime.Object, error) {
		options := action.(k8stesting.ListActionImpl).GetListOptions()
		require.EqualValues(t, 200, options.Limit)
		calls++
		if calls == 1 {
			require.Empty(t, options.Continue)
			return true, &v1alpha1.ClusterList{ListMeta: metav1.ListMeta{Continue: "next"}, Items: []v1alpha1.Cluster{{Spec: v1alpha1.ClusterSpec{AgentNamespace: "foreign"}}}}, nil
		}
		require.Equal(t, "next", options.Continue)
		return true, &v1alpha1.ClusterList{Items: []v1alpha1.Cluster{{ObjectMeta: metav1.ObjectMeta{Name: "candidate"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "scope"}}}}, nil
	})
	s := &Server{rlarkClient: client}
	candidates, err := s.nodeScopeCandidates(context.Background(), "scope", true)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, "candidate", candidates[0].Name)
	require.Equal(t, 2, calls)
}
