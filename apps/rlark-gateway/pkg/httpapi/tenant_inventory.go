package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodehealth"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// allocatedInventory contains the current tenant's assigned Nodes, grouped by
// their authoritative agent namespace. Missing or ambiguous assignments grant
// no access. In particular, unlabelled infrastructure is not a default grant.
type allocatedInventory struct {
	clusters map[string]api.Cluster
	nodes    map[string][]api.Node
}

func (g *Gateway) allocatedNodeInventory(ctx context.Context, tenantID string) (*allocatedInventory, error) {
	if tenantID == "" || g.tenancy == nil {
		return nil, fmt.Errorf("tenant allocation store is unavailable")
	}
	bindings, err := g.tenancy.stores.ListUsageBindings(ctx, tenant.ListUsageBindingsOptions{TenantID: tenantID, ResourceKind: "Node"})
	if err != nil {
		return nil, fmt.Errorf("list node allocations: %w", err)
	}
	grants := make(map[string]bool)
	now := time.Now()
	for _, binding := range bindings {
		if binding.TenantID == tenantID && binding.ResourceKind == "Node" && (binding.ExpiresAt == nil || now.Before(*binding.ExpiresAt)) {
			grants[binding.ResourceName] = true
		}
	}
	if len(grants) == 0 {
		return &allocatedInventory{}, nil
	}
	return readNodeInventory(ctx, g.kubeClient, func(node *api.Node) bool { return grants[node.Name] })
}

// LegacyDefaultNodes lists historical default-owned Nodes whose name and
// cluster placement still identify a single visible Node. The schema seed
// time fixes the upper bound even if migration is retried on a later startup.
func LegacyDefaultNodes(ctx context.Context, client versioned.Interface, cutoff time.Time) ([]string, error) {
	// Management creationTimestamp has second precision. An object stamped in
	// the seed second could have been created after the actual cutoff.
	cutoff = cutoff.Truncate(time.Second)
	existed := func(created metav1.Time) bool { return !created.IsZero() && created.Time.Before(cutoff) }
	view, err := readNodeInventory(ctx, client, func(node *api.Node) bool {
		return coretenant.IDOf(node) == tenant.DefaultID && existed(node.CreationTimestamp)
	})
	if err != nil {
		return nil, err
	}
	var names []string
	for ns, cluster := range view.clusters {
		if !existed(cluster.CreationTimestamp) {
			continue
		}
		for _, node := range view.nodes[ns] {
			names = append(names, node.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func readNodeInventory(ctx context.Context, client versioned.Interface, include func(*api.Node) bool) (*allocatedInventory, error) {
	view := &allocatedInventory{clusters: make(map[string]api.Cluster), nodes: make(map[string][]api.Node)}
	if client == nil {
		return nil, fmt.Errorf("management API is unavailable")
	}
	clusters, err := client.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list clusters: %w", err)
	}
	nodes, err := client.RlinfV1alpha1().Nodes(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	claims := make(map[string]int)
	for _, cluster := range clusters.Items {
		claims[cluster.Spec.AgentNamespace]++
	}
	// A legacy name-only grant cannot distinguish two Nodes in different clusters.
	counts := make(map[string]int, len(nodes.Items))
	for i := range nodes.Items {
		counts[nodes.Items[i].Name]++
	}
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if include(node) && counts[node.Name] == 1 && node.Namespace != "" && claims[node.Namespace] == 1 && node.DeletionTimestamp.IsZero() {
			view.nodes[node.Namespace] = append(view.nodes[node.Namespace], *node)
		}
	}
	for _, cluster := range clusters.Items {
		ns := cluster.Spec.AgentNamespace
		if cluster.Spec.Delisted || !cluster.DeletionTimestamp.IsZero() || clusterAgentNamespaceConflict(cluster) {
			delete(view.nodes, ns)
			continue
		}
		if len(view.nodes[ns]) > 0 {
			view.clusters[ns] = cluster
		}
	}
	return view, nil
}

// requestInventory returns nil for the global operator and for the legacy
// deployment without a tenancy store. Other callers must have a current tenant.
func (g *Gateway) requestInventory(c *gin.Context) (*allocatedInventory, tenantScope, bool) {
	if g.tenancy == nil {
		return nil, tenantScope{admin: true}, true
	}
	tc, apiErr := g.resolveTenantContext(c)
	if apiErr != nil {
		apiErr.respond(c)
		return nil, tenantScope{}, false
	}
	scope := tc.scope()
	if !authorizeTenantQuery(c, scope) {
		return nil, scope, false
	}
	if scope.admin {
		return nil, scope, true
	}
	if tc.current == nil {
		respondError(c, http.StatusForbidden, CodeForbidden, "current tenant is required")
		return nil, scope, false
	}
	view, err := g.allocatedNodeInventory(c.Request.Context(), tc.current.ID)
	if err != nil {
		respondError(c, http.StatusServiceUnavailable, CodeServiceUnavailable, "node allocations are temporarily unavailable")
		return nil, scope, false
	}
	return view, scope, true
}

func (v *allocatedInventory) nodePage(namespace string, cursor *nodeListContinue, limit int64) ([]api.Node, string) {
	items := []api.Node{}
	for ns, nodes := range v.nodes {
		if namespace != "" && ns != namespace {
			continue
		}
		for _, n := range nodes {
			if cursor == nil || nodeListKey(n) > nodeListCursorKey(*cursor) {
				items = append(items, n)
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return nodeListKey(items[i]) < nodeListKey(items[j]) })
	if int64(len(items)) > limit {
		items = items[:limit]
		return items, encodeNodeListContinue(items[len(items)-1])
	}
	return items, ""
}

func (g *Gateway) getInventoryNode(c *gin.Context) {
	view, _, ok := g.requestInventory(c)
	if !ok {
		return
	}
	if view == nil {
		g.handleGet("nodes")(c)
		return
	}
	ns := c.Query("namespace")
	if ns == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "namespace query parameter is required for namespaced resource: nodes")
		return
	}
	for i := range view.nodes[ns] {
		n := &view.nodes[ns][i]
		if n.Name == c.Param("name") {
			c.JSON(http.StatusOK, normalizedTenantObject(withRestoredTypeMeta(n)))
			return
		}
	}
	respondError(c, http.StatusNotFound, CodeResourceNotFound, "not found")
}

// writeTenantClusters serves both tenant cluster views from the same allocation
// snapshot. The global operator continues through the ordinary inventory path.
func (g *Gateway) writeTenantClusters(c *gin.Context, detail bool) bool {
	view, scope, ok := g.requestInventory(c)
	if !ok {
		return true
	}
	if view == nil {
		return false
	}
	id := c.Param("cluster_id")
	clusters := make([]ClusterInfo, 0, len(view.clusters))
	var running map[string]int
	for ns, cluster := range view.clusters {
		if detail && cluster.Name != id {
			continue
		}
		if running == nil {
			var err error
			running, err = g.clusterRunningJobs(c, scope)
			if err != nil {
				respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
				return true
			}
		}
		nodes := view.nodes[ns]
		if err := g.projectNodeHealth(c.Request.Context(), &cluster, nodes); err != nil {
			respondError(c, http.StatusServiceUnavailable, CodeServiceUnavailable, err.Error())
			return true
		}
		info := buildClusterInfo(cluster, nodes, running[ns])
		if detail {
			c.JSON(http.StatusOK, gin.H{"success": true, "data": ClusterDetail{ClusterInfo: info, Nodes: nodes}})
			return true
		}
		clusters = append(clusters, info)
	}
	if detail {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "cluster not found")
		return true
	}
	sort.Slice(clusters, func(i, j int) bool { return clusters[i].Name < clusters[j].Name })
	c.JSON(http.StatusOK, gin.H{"success": true, "data": clusters})
	return true
}

func (g *Gateway) projectNodeHealth(ctx context.Context, cluster *api.Cluster, nodes []api.Node) error {
	if cluster.Spec.EffectiveManagementMode() != api.ClusterManagementModeNodeOnly {
		summary := nodehealth.SummarizeWorkers(nodes)
		summary.Apply(&cluster.Status)
		switch cluster.Status.Phase {
		case api.ClusterOnline, api.ClusterOffline, api.ClusterDowngraded:
			cluster.Status.Phase = summary.Phase()
		}
		return nil
	}
	if g.rawClient == nil {
		return fmt.Errorf("node service leases are unavailable")
	}
	leases, err := g.rawClient.CoordinationV1().Leases(cluster.Spec.AgentNamespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list node service leases: %w", err)
	}
	access, reason := nodehealth.ApplyNodeServices(cluster, nodes, leases.Items, time.Now())
	cluster.Status.Conditions = slices.Clone(cluster.Status.Conditions)
	apimeta.SetStatusCondition(&cluster.Status.Conditions, metav1.Condition{Type: "AccessReady", Status: access, Reason: reason})
	return nil
}
