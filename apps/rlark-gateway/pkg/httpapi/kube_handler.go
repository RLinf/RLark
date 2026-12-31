package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"

	versioned "github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/resources"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodeplacement"
	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// resourceAccessor encapsulates Kubernetes client operations for a specific resource type.
type resourceAccessor struct {
	list   func(ctx context.Context, namespace string, opts metav1.ListOptions) (any, error)
	get    func(ctx context.Context, namespace, name string, opts metav1.GetOptions) (any, error)
	create func(ctx context.Context, namespace string, body json.RawMessage) (any, error)
	update func(ctx context.Context, namespace, name string, body json.RawMessage) (any, error)
	patch  func(ctx context.Context, namespace, name string, data []byte) (any, error)
	delete func(ctx context.Context, namespace, name string, opts metav1.DeleteOptions) error
}

// kubeClient wraps the typed CRUD operations for a Kubernetes resource type T.
// It centralizes the common create/update/patch/delete patterns so that each
// resource only needs to provide thin closures that call the typed client methods.
type kubeClient[T any] struct {
	doList   func(ctx context.Context, namespace string, opts metav1.ListOptions) (any, error)
	doGet    func(ctx context.Context, namespace, name string, opts metav1.GetOptions) (*T, error)
	doCreate func(ctx context.Context, namespace string, obj *T, opts metav1.CreateOptions) (*T, error)
	doUpdate func(ctx context.Context, namespace string, obj *T, opts metav1.UpdateOptions) (*T, error)
	doPatch  func(ctx context.Context, namespace, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*T, error)
	doDelete func(ctx context.Context, namespace, name string, opts metav1.DeleteOptions) error
}

// accessor builds a resourceAccessor from the typed Kubernetes client,
// handling unmarshal, ResourceVersion propagation, and option wrapping.
func (c *kubeClient[T]) accessor() *resourceAccessor {
	accessor := (resources.Client[T]{
		List: c.doList, Get: c.doGet, Create: c.doCreate, Update: c.doUpdate,
		Patch: c.doPatch, Delete: c.doDelete,
	}).Accessor()
	return &resourceAccessor{
		list: accessor.List, get: accessor.Get, create: accessor.Create,
		update: accessor.Update, patch: accessor.Patch, delete: c.doDelete,
	}
}

// isNamespacedResource reports whether a resource type lives inside a Kubernetes
// namespace and therefore requires a namespace query parameter for single-object
// operations (get, update, patch, delete). Resources not listed here are treated
// as cluster-scoped.
func isNamespacedResource(resource string) bool {
	switch resource {
	case "nodes", "tasks", "pods":
		return true
	}
	return false
}

// registerAccessors builds the resourceAccessor map for all supported resources.
func registerAccessors(client versioned.Interface) map[string]*resourceAccessor {
	return map[string]*resourceAccessor{
		"jobs": (&kubeClient[rlarkiov1alpha1.Job]{
			doList: func(ctx context.Context, _ string, opts metav1.ListOptions) (any, error) {
				return client.RlinfV1alpha1().Jobs().List(ctx, opts)
			},
			doGet: func(ctx context.Context, _, name string, opts metav1.GetOptions) (*rlarkiov1alpha1.Job, error) {
				return client.RlinfV1alpha1().Jobs().Get(ctx, name, opts)
			},
			doCreate: func(ctx context.Context, _ string, obj *rlarkiov1alpha1.Job, opts metav1.CreateOptions) (*rlarkiov1alpha1.Job, error) {
				return client.RlinfV1alpha1().Jobs().Create(ctx, obj, opts)
			},
			doUpdate: func(ctx context.Context, _ string, obj *rlarkiov1alpha1.Job, opts metav1.UpdateOptions) (*rlarkiov1alpha1.Job, error) {
				return client.RlinfV1alpha1().Jobs().Update(ctx, obj, opts)
			},
			doPatch: func(ctx context.Context, _, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*rlarkiov1alpha1.Job, error) {
				return client.RlinfV1alpha1().Jobs().Patch(ctx, name, pt, data, opts, subresources...)
			},
			doDelete: func(ctx context.Context, _, name string, opts metav1.DeleteOptions) error {
				return client.RlinfV1alpha1().Jobs().Delete(ctx, name, opts)
			},
		}).accessor(),

		"workflows": (&kubeClient[rlarkiov1alpha1.Workflow]{
			doList: func(ctx context.Context, _ string, opts metav1.ListOptions) (any, error) {
				return client.RlinfV1alpha1().Workflows().List(ctx, opts)
			},
			doGet: func(ctx context.Context, _, name string, opts metav1.GetOptions) (*rlarkiov1alpha1.Workflow, error) {
				return client.RlinfV1alpha1().Workflows().Get(ctx, name, opts)
			},
			doCreate: func(ctx context.Context, _ string, obj *rlarkiov1alpha1.Workflow, opts metav1.CreateOptions) (*rlarkiov1alpha1.Workflow, error) {
				return client.RlinfV1alpha1().Workflows().Create(ctx, obj, opts)
			},
			doUpdate: func(ctx context.Context, _ string, obj *rlarkiov1alpha1.Workflow, opts metav1.UpdateOptions) (*rlarkiov1alpha1.Workflow, error) {
				return client.RlinfV1alpha1().Workflows().Update(ctx, obj, opts)
			},
			doPatch: func(ctx context.Context, _, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*rlarkiov1alpha1.Workflow, error) {
				return client.RlinfV1alpha1().Workflows().Patch(ctx, name, pt, data, opts, subresources...)
			},
			doDelete: func(ctx context.Context, _, name string, opts metav1.DeleteOptions) error {
				return client.RlinfV1alpha1().Workflows().Delete(ctx, name, opts)
			},
		}).accessor(),

		"nodes": (&kubeClient[rlarkiov1alpha1.Node]{
			doList: func(ctx context.Context, ns string, opts metav1.ListOptions) (any, error) {
				return client.RlinfV1alpha1().Nodes(ns).List(ctx, opts)
			},
			doGet: func(ctx context.Context, ns, name string, opts metav1.GetOptions) (*rlarkiov1alpha1.Node, error) {
				return client.RlinfV1alpha1().Nodes(ns).Get(ctx, name, opts)
			},
			doCreate: func(ctx context.Context, ns string, obj *rlarkiov1alpha1.Node, opts metav1.CreateOptions) (*rlarkiov1alpha1.Node, error) {
				return client.RlinfV1alpha1().Nodes(ns).Create(ctx, obj, opts)
			},
			doUpdate: func(ctx context.Context, ns string, obj *rlarkiov1alpha1.Node, opts metav1.UpdateOptions) (*rlarkiov1alpha1.Node, error) {
				return client.RlinfV1alpha1().Nodes(ns).Update(ctx, obj, opts)
			},
			doPatch: func(ctx context.Context, ns, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*rlarkiov1alpha1.Node, error) {
				return client.RlinfV1alpha1().Nodes(ns).Patch(ctx, name, pt, data, opts, subresources...)
			},
			doDelete: func(ctx context.Context, ns, name string, opts metav1.DeleteOptions) error {
				return client.RlinfV1alpha1().Nodes(ns).Delete(ctx, name, opts)
			},
		}).accessor(),

		"tasks": (&kubeClient[rlarkiov1alpha1.Task]{
			doList: func(ctx context.Context, ns string, opts metav1.ListOptions) (any, error) {
				return client.RlinfV1alpha1().Tasks(ns).List(ctx, opts)
			},
			doGet: func(ctx context.Context, ns, name string, opts metav1.GetOptions) (*rlarkiov1alpha1.Task, error) {
				return client.RlinfV1alpha1().Tasks(ns).Get(ctx, name, opts)
			},
			doCreate: func(ctx context.Context, ns string, obj *rlarkiov1alpha1.Task, opts metav1.CreateOptions) (*rlarkiov1alpha1.Task, error) {
				return client.RlinfV1alpha1().Tasks(ns).Create(ctx, obj, opts)
			},
			doUpdate: func(ctx context.Context, ns string, obj *rlarkiov1alpha1.Task, opts metav1.UpdateOptions) (*rlarkiov1alpha1.Task, error) {
				return client.RlinfV1alpha1().Tasks(ns).Update(ctx, obj, opts)
			},
			doPatch: func(ctx context.Context, ns, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*rlarkiov1alpha1.Task, error) {
				return client.RlinfV1alpha1().Tasks(ns).Patch(ctx, name, pt, data, opts, subresources...)
			},
			doDelete: func(ctx context.Context, ns, name string, opts metav1.DeleteOptions) error {
				return client.RlinfV1alpha1().Tasks(ns).Delete(ctx, name, opts)
			},
		}).accessor(),

		"pods": (&kubeClient[rlarkiov1alpha1.Pod]{
			doList: func(ctx context.Context, ns string, opts metav1.ListOptions) (any, error) {
				return client.RlinfV1alpha1().Pods(ns).List(ctx, opts)
			},
			doGet: func(ctx context.Context, ns, name string, opts metav1.GetOptions) (*rlarkiov1alpha1.Pod, error) {
				return client.RlinfV1alpha1().Pods(ns).Get(ctx, name, opts)
			},
			doCreate: func(ctx context.Context, ns string, obj *rlarkiov1alpha1.Pod, opts metav1.CreateOptions) (*rlarkiov1alpha1.Pod, error) {
				return client.RlinfV1alpha1().Pods(ns).Create(ctx, obj, opts)
			},
			doUpdate: func(ctx context.Context, ns string, obj *rlarkiov1alpha1.Pod, opts metav1.UpdateOptions) (*rlarkiov1alpha1.Pod, error) {
				return client.RlinfV1alpha1().Pods(ns).Update(ctx, obj, opts)
			},
			doPatch: func(ctx context.Context, ns, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*rlarkiov1alpha1.Pod, error) {
				return client.RlinfV1alpha1().Pods(ns).Patch(ctx, name, pt, data, opts, subresources...)
			},
			doDelete: func(ctx context.Context, ns, name string, opts metav1.DeleteOptions) error {
				return client.RlinfV1alpha1().Pods(ns).Delete(ctx, name, opts)
			},
		}).accessor(),

		"domains": (&kubeClient[rlarkiov1alpha1.Domain]{
			doList: func(ctx context.Context, _ string, opts metav1.ListOptions) (any, error) {
				return client.RlinfV1alpha1().Domains().List(ctx, opts)
			},
			doGet: func(ctx context.Context, _, name string, opts metav1.GetOptions) (*rlarkiov1alpha1.Domain, error) {
				return client.RlinfV1alpha1().Domains().Get(ctx, name, opts)
			},
			doCreate: func(ctx context.Context, _ string, obj *rlarkiov1alpha1.Domain, opts metav1.CreateOptions) (*rlarkiov1alpha1.Domain, error) {
				return client.RlinfV1alpha1().Domains().Create(ctx, obj, opts)
			},
			doUpdate: func(ctx context.Context, _ string, obj *rlarkiov1alpha1.Domain, opts metav1.UpdateOptions) (*rlarkiov1alpha1.Domain, error) {
				return client.RlinfV1alpha1().Domains().Update(ctx, obj, opts)
			},
			doPatch: func(ctx context.Context, _, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*rlarkiov1alpha1.Domain, error) {
				return client.RlinfV1alpha1().Domains().Patch(ctx, name, pt, data, opts, subresources...)
			},
			doDelete: func(ctx context.Context, _, name string, opts metav1.DeleteOptions) error {
				return client.RlinfV1alpha1().Domains().Delete(ctx, name, opts)
			},
		}).accessor(),

		"upgradejobs": (&kubeClient[rlarkiov1alpha1.UpgradeJob]{
			doList: func(ctx context.Context, _ string, opts metav1.ListOptions) (any, error) {
				return client.RlinfV1alpha1().UpgradeJobs().List(ctx, opts)
			},
			doGet: func(ctx context.Context, _, name string, opts metav1.GetOptions) (*rlarkiov1alpha1.UpgradeJob, error) {
				return client.RlinfV1alpha1().UpgradeJobs().Get(ctx, name, opts)
			},
			doCreate: func(ctx context.Context, _ string, obj *rlarkiov1alpha1.UpgradeJob, opts metav1.CreateOptions) (*rlarkiov1alpha1.UpgradeJob, error) {
				return client.RlinfV1alpha1().UpgradeJobs().Create(ctx, obj, opts)
			},
			doUpdate: func(ctx context.Context, _ string, obj *rlarkiov1alpha1.UpgradeJob, opts metav1.UpdateOptions) (*rlarkiov1alpha1.UpgradeJob, error) {
				return client.RlinfV1alpha1().UpgradeJobs().Update(ctx, obj, opts)
			},
			doPatch: func(ctx context.Context, _, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*rlarkiov1alpha1.UpgradeJob, error) {
				return client.RlinfV1alpha1().UpgradeJobs().Patch(ctx, name, pt, data, opts, subresources...)
			},
			doDelete: func(ctx context.Context, _, name string, opts metav1.DeleteOptions) error {
				return client.RlinfV1alpha1().UpgradeJobs().Delete(ctx, name, opts)
			},
		}).accessor(),
	}
}

type nodeListContinue struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type nodeLister interface {
	List(ctx context.Context, namespace string, opts metav1.ListOptions) (*rlarkiov1alpha1.NodeList, error)
}

type nodeListerFunc func(ctx context.Context, namespace string, opts metav1.ListOptions) (*rlarkiov1alpha1.NodeList, error)

func (f nodeListerFunc) List(ctx context.Context, namespace string, opts metav1.ListOptions) (*rlarkiov1alpha1.NodeList, error) {
	return f(ctx, namespace, opts)
}

type kubeNodeLister struct {
	client versioned.Interface
}

func (l kubeNodeLister) List(ctx context.Context, namespace string, opts metav1.ListOptions) (*rlarkiov1alpha1.NodeList, error) {
	return l.client.RlinfV1alpha1().Nodes(namespace).List(ctx, opts)
}

func (g *Gateway) nodes() nodeLister {
	if g.nodeLister != nil {
		return g.nodeLister
	}
	return kubeNodeLister{client: g.kubeClient}
}

func (g *Gateway) handleListNodes(c *gin.Context) {
	if g.kubeClient == nil {
		respondError(c, http.StatusInternalServerError, CodeNotConfigured, "Kubernetes client is not configured")
		return
	}

	opts, err := parseKubeListOptions(c)
	if err != nil {
		respondInvalidQueryParam(c, err)
		return
	}
	if opts.FieldSelector != "" || opts.LabelSelector != "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "fieldSelector and labelSelector are not supported for aggregated Node lists")
		return
	}

	view, _, ok := g.requestInventory(c)
	if !ok {
		return
	}
	if view != nil {
		cursor, err := decodeNodeListContinue(opts.Continue)
		if err != nil {
			respondInvalidQueryParam(c, invalidParam("continue", err.Error()))
			return
		}
		items, next := view.nodePage(c.Query("namespace"), cursor, opts.Limit)
		c.JSON(http.StatusOK, nodeListResponse(opts.Limit, items, next, -1))
		return
	}
	scope, ok := g.tenantScopeFor(c, "nodes")
	if !ok {
		return
	}
	if !authorizeTenantQuery(c, scope) {
		return
	}

	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(c.Request.Context(), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	clusterNamespaces := uniqueClusterNamespaces(c.Request.Context(), visibleClusterNamespaces(clusters.Items, c.GetString(authRoleKey) == "admin"))

	requestedNamespace := c.Query("namespace")
	if requestedNamespace != "" {
		if _, ok := clusterNamespaces[requestedNamespace]; !ok {
			c.JSON(http.StatusOK, nodeListResponse(opts.Limit, []rlarkiov1alpha1.Node{}, "", 0))
			return
		}
		clusterNamespaces = map[string]struct{}{requestedNamespace: {}}
	}

	cursor, err := decodeNodeListContinue(opts.Continue)
	if err != nil {
		respondInvalidQueryParam(c, invalidParam("continue", err.Error()))
		return
	}

	items, hasMore, err := g.listAggregatedNodes(c.Request.Context(), clusterNamespaces, cursor, opts.Limit, func(node rlarkiov1alpha1.Node) bool {
		return scope.allowsResource("nodes", node.Name, coretenant.IDOf(&node))
	})
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	next := ""
	if hasMore {
		next = encodeNodeListContinue(items[len(items)-1])
	}
	c.JSON(http.StatusOK, nodeListResponse(opts.Limit, items, next, -1))
}

func (g *Gateway) listAggregatedNodes(ctx context.Context, namespaces map[string]struct{}, cursor *nodeListContinue, limit int64, keep func(rlarkiov1alpha1.Node) bool) ([]rlarkiov1alpha1.Node, bool, error) {
	items := make([]rlarkiov1alpha1.Node, 0, limit+1)
	orderedNamespaces := make([]string, 0, len(namespaces))
	for namespace := range namespaces {
		if cursor == nil || namespace >= cursor.Namespace {
			orderedNamespaces = append(orderedNamespaces, namespace)
		}
	}
	sort.Strings(orderedNamespaces)

	// orderedNamespaces is sorted and the management API returns objects in name
	// order within a namespace, so items is already globally ordered by
	// nodeListKey. Stop as soon as one extra visible item beyond limit is
	// collected so that memory and the number of upstream requests stay bounded
	// by the number of objects actually returned to the caller rather than by
	// the number of upstream objects. keep may therefore drop an arbitrary
	// number of nodes; the loop keeps paging until it finds enough visible ones
	// or the management API is exhausted.
	for _, namespace := range orderedNamespaces {
		continueToken := ""
		for int64(len(items)) <= limit {
			nodes, err := g.nodes().List(ctx, namespace, metav1.ListOptions{Limit: limit + 1, Continue: continueToken})
			if err != nil {
				return nil, false, err
			}
			for _, node := range nodes.Items {
				if cursor != nil && nodeListKey(node) <= nodeListCursorKey(*cursor) {
					continue
				}
				if keep != nil && !keep(node) {
					continue
				}
				items = append(items, node)
				if int64(len(items)) > limit {
					break
				}
			}
			if nodes.Continue == "" {
				break
			}
			continueToken = nodes.Continue
		}
		if int64(len(items)) > limit {
			break
		}
	}
	hasMore := int64(len(items)) > limit
	if hasMore {
		items = items[:limit]
	}
	return items, hasMore, nil
}

func visibleClusterNamespaces(clusters []rlarkiov1alpha1.Cluster, includeDelisted bool) []rlarkiov1alpha1.Cluster {
	if includeDelisted {
		return clusters
	}

	visible := make([]rlarkiov1alpha1.Cluster, 0, len(clusters))
	for _, cluster := range clusters {
		if !cluster.Spec.Delisted {
			visible = append(visible, cluster)
		}
	}
	return visible
}

func uniqueClusterNamespaces(ctx context.Context, clusters []rlarkiov1alpha1.Cluster) map[string]struct{} {
	namespaces := make(map[string]string, len(clusters))
	for _, cluster := range clusters {
		namespace := cluster.Spec.AgentNamespace
		if namespace == "" {
			continue
		}
		if owner, ok := namespaces[namespace]; ok && owner != cluster.Name {
			log.FromContext(ctx).Info("Multiple Clusters claim the same agent namespace; using the namespace once", log.FieldAgentNamespace, namespace, "clusters", []string{owner, cluster.Name})
			continue
		}
		namespaces[namespace] = cluster.Name
	}
	result := make(map[string]struct{}, len(namespaces))
	for namespace := range namespaces {
		result[namespace] = struct{}{}
	}
	return result
}

func decodeNodeListContinue(token string) (*nodeListContinue, error) {
	if token == "" {
		return nil, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, fmt.Errorf("must be a valid Node list continue token")
	}
	var cursor nodeListContinue
	if err := json.Unmarshal(data, &cursor); err != nil || cursor.Namespace == "" || cursor.Name == "" {
		return nil, fmt.Errorf("must be a valid Node list continue token")
	}
	return &cursor, nil
}

func encodeNodeListContinue(node rlarkiov1alpha1.Node) string {
	data, _ := json.Marshal(nodeListContinue{Namespace: node.Namespace, Name: node.Name})
	return base64.RawURLEncoding.EncodeToString(data)
}

func nodeListKey(node rlarkiov1alpha1.Node) string {
	return node.Namespace + "\x00" + node.Name
}

func nodeListCursorKey(cursor nodeListContinue) string {
	return cursor.Namespace + "\x00" + cursor.Name
}

func nodeListResponse(limit int64, items []rlarkiov1alpha1.Node, continueToken string, total int) map[string]any {
	response := map[string]any{
		"apiVersion": rlarkiov1alpha1.SchemeGroupVersion.String(),
		"kind":       "NodeList",
		"items":      items,
		"limit":      limit,
		"hasMore":    continueToken != "",
		"total":      total,
	}
	if continueToken != "" {
		response["metadata"] = map[string]string{"continue": continueToken}
	}
	return normalizedTenantObject(response).(map[string]any)
}

// --- Generic Kubernetes client handlers using resourceAccessor ---

func (g *Gateway) handleListJobsKube(c *gin.Context) {
	a, ok := g.accessors["jobs"]
	if !ok {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "unknown resource: jobs")
		return
	}

	scope, ok := g.tenantScopeFor(c, "jobs")
	if !ok {
		return
	}
	if !authorizeTenantQuery(c, scope) {
		return
	}

	opts, err := parseKubeListOptions(c)
	if err != nil {
		respondInvalidQueryParam(c, err)
		return
	}

	result, err := a.list(c.Request.Context(), c.Query("namespace"), opts)
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	jobs := result.(*rlarkiov1alpha1.JobList)
	if err := scope.restrictKubeList(jobs, "jobs"); err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to apply tenant scope")
		return
	}
	selectors := parseTagSelectors(c.Query("tagSelector"))
	if len(selectors) > 0 {
		items := jobs.Items[:0]
		for _, job := range jobs.Items {
			if jobMatchesTagSelectors(job, selectors) {
				items = append(items, job)
			}
		}
		jobs.Items = items
	}
	// tagSelector removes items after the server already applied the window, so
	// the reported window no longer describes the returned set. hasMore still
	// reflects the untruncated server list and total is left to the server.
	c.JSON(http.StatusOK, withListEnvelope(normalizedTenantObject(jobs), int(opts.Limit)))
}

func (g *Gateway) handleListJobTagsKube(c *gin.Context) {
	a, ok := g.accessors["jobs"]
	if !ok {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "unknown resource: jobs")
		return
	}
	scope, ok := g.tenantScopeFor(c, "jobs")
	if !ok {
		return
	}
	if !authorizeTenantQuery(c, scope) {
		return
	}
	result, err := a.list(c.Request.Context(), c.Query("namespace"), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	jobs := result.(*rlarkiov1alpha1.JobList)
	// The tag vocabulary is derived from Job objects, so it is restricted to
	// the caller scope as well: an unrestricted aggregation would disclose tag
	// keys and values belonging to other tenants.
	if err := scope.restrictKubeList(jobs, "jobs"); err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to apply tenant scope")
		return
	}
	tags := collectJobTags(jobs.Items)
	c.JSON(http.StatusOK, gin.H{"items": tags})
}

func parseTagSelectors(raw string) map[string]map[string]struct{} {
	selectors := make(map[string]map[string]struct{})
	for _, pair := range strings.Split(raw, ",") {
		parts := strings.SplitN(pair, "=", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			continue
		}
		if selectors[parts[0]] == nil {
			selectors[parts[0]] = make(map[string]struct{})
		}
		selectors[parts[0]][parts[1]] = struct{}{}
	}
	return selectors
}

func jobMatchesTagSelectors(job rlarkiov1alpha1.Job, selectors map[string]map[string]struct{}) bool {
	for key, values := range selectors {
		matched := false
		for _, tag := range job.Spec.Tags {
			if tag.Key != key {
				continue
			}
			for _, value := range tag.Values {
				if _, ok := values[value]; ok {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// parseKubeListOptions builds Kubernetes list options from the query string. An
// unusable value is rejected rather than silently ignored, so that a caller
// cannot believe a pagination window was applied when it was not. The window is
// bounded even when the caller asks for no window, so that an omitted limit
// cannot turn into an unbounded management-API scan.
func parseKubeListOptions(c *gin.Context) (metav1.ListOptions, error) {
	opts := metav1.ListOptions{Limit: maxListLimit}
	if limit := c.Query("limit"); limit != "" {
		n, err := strconv.Atoi(limit)
		switch {
		case err != nil:
			return opts, invalidParam("limit", "must be an integer")
		case n <= 0:
			return opts, invalidParam("limit", "must be greater than 0")
		case n > maxListLimit:
			return opts, invalidParam("limit", fmt.Sprintf("must not exceed %d", maxListLimit))
		}
		opts.Limit = int64(n)
	}
	// The management API paginates with an opaque continue token and has no
	// offset. Accepting "offset" here would return the first page while the
	// caller believes it skipped ahead, so the parameter is refused instead.
	if c.Query("offset") != "" {
		return opts, invalidParam("offset", "is not supported for this resource; page with \"continue\" instead")
	}
	opts.Continue = c.Query("continue")
	opts.FieldSelector = c.Query("fieldSelector")
	opts.LabelSelector = c.Query("labelSelector")
	return opts, nil
}

func (g *Gateway) handleListKube(c *gin.Context, resource string) {
	a, ok := g.accessors[resource]
	if !ok {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "unknown resource: "+resource)
		return
	}

	scope, ok := g.tenantScopeFor(c, resource)
	if !ok {
		return
	}
	if !authorizeTenantQuery(c, scope) {
		return
	}

	ctx := c.Request.Context()
	namespace := c.Query("namespace")

	opts, err := parseKubeListOptions(c)
	if err != nil {
		respondInvalidQueryParam(c, err)
		return
	}

	result, err := a.list(ctx, namespace, opts)
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	if err := scope.restrictKubeList(result, resource); err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to apply tenant scope")
		return
	}
	c.JSON(http.StatusOK, withListEnvelope(normalizedTenantObject(result), int(opts.Limit)))
}

func (g *Gateway) handleGetKube(c *gin.Context, resource string) {
	a, ok := g.accessors[resource]
	if !ok {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "unknown resource: "+resource)
		return
	}

	scope, ok := g.tenantScopeFor(c, resource)
	if !ok {
		return
	}

	ctx := c.Request.Context()
	name := c.Param("name")
	namespace := c.Query("namespace")

	if isNamespacedResource(resource) && namespace == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest,
			"namespace query parameter is required for namespaced resource: "+resource)
		return
	}

	result, err := a.get(ctx, namespace, name, metav1.GetOptions{})
	if err != nil {
		// Mapped from the Kubernetes reason rather than reported as 404, so that a
		// missing object is distinguishable from an unreachable management API.
		respondKubeError(c, err.Error(), err)
		return
	}
	tenantID, err := tenantIDOfObject(result)
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to inspect object metadata")
		return
	}
	if !scope.allowsResource(resource, name, tenantID) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "not found")
		return
	}
	c.JSON(http.StatusOK, normalizedTenantObject(withRestoredTypeMeta(result)))
}

// kubeObjectScheme resolves the GroupVersionKind of the typed objects the
// Kubernetes client returns. It is the only way back to the TypeMeta that the
// typed client deliberately clears.
var kubeObjectScheme = func() *runtime.Scheme {
	scheme := runtime.NewScheme()
	utilruntime.Must(rlarkiov1alpha1.AddToScheme(scheme))
	return scheme
}()

// withRestoredTypeMeta restores apiVersion and kind on a typed object read from
// the Kubernetes API. The typed client clears TypeMeta and both fields are
// omitempty, so without this the Kubernetes-backed single-object read would
// answer without a kind while the database-backed read keeps it, leaving one
// REST endpoint with two response shapes depending on the resource.
//
// The object is copied before stamping because the accessor may hand back a
// pointer that other readers share.
func withRestoredTypeMeta(value any) any {
	object, ok := value.(runtime.Object)
	if !ok {
		return value
	}
	if !object.GetObjectKind().GroupVersionKind().Empty() {
		return value
	}
	kinds, _, err := kubeObjectScheme.ObjectKinds(object)
	if err != nil || len(kinds) == 0 {
		return value
	}
	restored := object.DeepCopyObject()
	restored.GetObjectKind().SetGroupVersionKind(kinds[0])
	return restored
}

func normalizedTenantObject(value any) any {
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var root map[string]any
	if json.Unmarshal(data, &root) != nil {
		return value
	}
	if items, ok := root["items"].([]any); ok {
		for _, item := range items {
			if object, ok := item.(map[string]any); ok {
				normalizeTenantMap(object)
			}
		}
	} else {
		normalizeTenantMap(root)
	}
	return root
}

// withListEnvelope adds the shared pagination fields to a normalized Kubernetes
// list response so that a client sees the same contract on both the Kubernetes
// and the database-backed list path.
//
// The Kubernetes continue token stays inside metadata on purpose: it is only
// valid for a direct Kubernetes list and must not become the archive pagination
// contract. offset is therefore not reported here, and total is only reported
// when the server actually gave us enough information to compute it.
func withListEnvelope(normalized any, limit int) any {
	root, ok := normalized.(map[string]any)
	if !ok {
		return normalized
	}
	items, ok := root["items"].([]any)
	if !ok {
		return normalized
	}

	cont := ""
	remaining := -1
	if meta, ok := root["metadata"].(map[string]any); ok {
		cont, _ = meta["continue"].(string)
		if raw, ok := meta["remainingItemCount"].(float64); ok {
			remaining = int(raw)
		}
	}

	root["limit"] = limit
	root["hasMore"] = cont != ""
	switch {
	case cont == "":
		root["total"] = len(items)
	case remaining >= 0:
		root["total"] = len(items) + remaining
	}
	return root
}

const (
	jobDisplayNameAnnotation = "rlark.io/display-name"
	maxJobNameLength         = 50
)

func prepareJobForCreate(body []byte) ([]byte, error) {
	var job rlarkiov1alpha1.Job
	if err := json.Unmarshal(body, &job); err != nil {
		return nil, err
	}

	displayName := strings.TrimSpace(job.Annotations[jobDisplayNameAnnotation])
	if displayName == "" {
		displayName = job.Name
	}
	if len(displayName) > maxJobNameLength {
		return nil, fmt.Errorf("job name cannot exceed %d characters", maxJobNameLength)
	}
	if job.Annotations == nil {
		job.Annotations = make(map[string]string)
	}
	if displayName != "" {
		job.Annotations[jobDisplayNameAnnotation] = displayName
	}
	delete(job.Annotations, rlarkiov1alpha1.JobOriginalCreatedAtAnnotation)
	job.Name = "jo-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	job.GenerateName = ""

	return json.Marshal(&job)
}

// resolveCreatorIdentity maps the authenticated subject to the stable user ID
// and the current username snapshot recorded on created objects.
func (g *Gateway) resolveCreatorIdentity(c *gin.Context) (createdBy, createdByUsername string, ok bool) {
	subject := c.GetString(authSubjectKey)
	caller, err := g.requestUser(c, subject)
	if err != nil || caller == nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to resolve the creator identity")
		return "", "", false
	}
	return caller.ID, caller.Username, true
}

func prepareTenantResourceForCreate(body []byte, tenantID, createdBy, createdByUsername string) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, fmt.Errorf("expected a resource object")
	}
	metadata := map[string]any{}
	if raw := object["metadata"]; raw != nil && string(raw) != "null" {
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return nil, err
		}
	}
	labels, _ := metadata["labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
		metadata["labels"] = labels
	}
	labels[coretenant.IDLabel] = tenantID
	annotations, _ := metadata["annotations"].(map[string]any)
	if annotations == nil {
		annotations = map[string]any{}
		metadata["annotations"] = annotations
	}
	// created-by carries the stable Subject ID; the username is a separate
	// snapshot so that renaming an account does not change who owns the object.
	// Whitespace-only values count as absent, matching tenant.SetIdentity, so a
	// blank annotation is never written.
	createdBy = strings.TrimSpace(createdBy)
	createdByUsername = strings.TrimSpace(createdByUsername)
	if createdBy != "" {
		annotations[coretenant.CreatedByAnnotation] = createdBy
	} else {
		delete(annotations, coretenant.CreatedByAnnotation)
	}
	if createdByUsername != "" {
		annotations[coretenant.CreatedByUsernameAnnotation] = createdByUsername
	} else {
		delete(annotations, coretenant.CreatedByUsernameAnnotation)
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	object["metadata"] = encoded
	return json.Marshal(object)
}

// preserveTenantIdentity rewrites the tenant label and creator annotations of an
// update body from the stored object, so that a caller cannot move an object to
// another tenant or claim authorship by editing metadata.
func preserveTenantIdentity(body []byte, existing metav1.Object, replacementMeta *metav1.ObjectMeta) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, fmt.Errorf("expected a resource object")
	}
	if meta := replacementMeta; meta != nil {
		// A Job PUT supplies labels and annotations, not the target's lifecycle.
		edits := struct{ Labels, Annotations map[string]string }{meta.Labels, meta.Annotations}
		if raw := object["metadata"]; raw != nil {
			if err := json.Unmarshal(raw, &edits); err != nil {
				return nil, err
			}
		}
		meta.Labels, meta.Annotations = edits.Labels, edits.Annotations
		raw, err := json.Marshal(meta)
		if err != nil {
			return nil, err
		}
		object["metadata"] = raw
	}
	metadata := map[string]any{}
	if raw := object["metadata"]; raw != nil && string(raw) != "null" {
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return nil, err
		}
	}
	metadata["name"] = existing.GetName()
	metadata["namespace"] = existing.GetNamespace()
	metadata["uid"] = existing.GetUID()
	metadata["resourceVersion"] = existing.GetResourceVersion()
	labels, _ := metadata["labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
		metadata["labels"] = labels
	}
	labels[coretenant.IDLabel] = coretenant.IDOf(existing)
	annotations, _ := metadata["annotations"].(map[string]any)
	if annotations == nil {
		annotations = map[string]any{}
		metadata["annotations"] = annotations
	}
	protected := []string{coretenant.CreatedByAnnotation, coretenant.CreatedByUsernameAnnotation}
	if _, ok := existing.(*rlarkiov1alpha1.Job); ok {
		protected = append(protected, rlarkiov1alpha1.JobOriginalCreatedAtAnnotation)
	}
	for _, key := range protected {
		if value := existing.GetAnnotations()[key]; value != "" {
			annotations[key] = value
		} else {
			delete(annotations, key)
		}
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	object["metadata"] = encoded
	return json.Marshal(object)
}

func isTenantResource(resource string) bool {
	return resource == "workflows" || resource == "jobs" || resource == "tasks"
}

func (g *Gateway) validateTaskCreateNamespace(ctx context.Context, task *rlarkiov1alpha1.Task, namespace, lang string) error {
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list Clusters for Task namespace %q: %w", namespace, err)
	}
	for _, cluster := range clusters.Items {
		if cluster.Spec.AgentNamespace != namespace {
			continue
		}
		modeAccepted := cluster.Spec.EffectiveManagementMode() == rlarkiov1alpha1.ClusterManagementModeClusterAgent
		if task != nil && task.Spec.Runtime.Kind == "Docker" && task.Spec.Workload.Kind == "rlinf.io/universal-pod" && task.Spec.Workload.Version == "v1" && task.Spec.Workload.Carrier.Type == "rlinf.io/universal-pod" && task.Spec.Workload.Carrier.Version == "v1" {
			modeAccepted = cluster.Spec.EffectiveManagementMode() == rlarkiov1alpha1.ClusterManagementModeNodeOnly
		}
		if !modeAccepted || cluster.Spec.Cordoned || cluster.Spec.Draining || cluster.Spec.Delisted {
			return errors.New(localizedMessage(lang,
				fmt.Sprintf("集群 %q 不接受新任务", cluster.Name),
				fmt.Sprintf("cluster %q does not accept new tasks", cluster.Name)))
		}
	}
	return nil
}

// A direct Task bypasses the Job controller's tenant-aware native node pinning.
// Only controller-issued Tasks are supported through tenant-scoped scheduling.
func (g *Gateway) admitDirectTask(c *gin.Context, resource string) bool {
	if resource == "tasks" && g.tenancy != nil {
		respondError(c, http.StatusForbidden, CodeForbidden, "submit a Job to schedule Tasks in a tenant")
		return false
	}
	return true
}

func (g *Gateway) validateWorkflowScheduling(c *gin.Context, resource string, body []byte) bool {
	if resource != "workflows" || g.tenancy == nil {
		return true
	}
	var w rlarkiov1alpha1.Workflow
	if err := json.Unmarshal(body, &w); err != nil {
		respondError(c, 400, CodeInvalidRequestBody, "invalid Workflow")
		return false
	}
	for _, template := range w.Spec.JobTemplates {
		job := rlarkiov1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: template.Name, Labels: w.Labels}, Spec: template.Spec}
		if !g.validateTenantJobScheduling(c, &job) {
			return false
		}
	}
	return true
}

// tenantMergePatch validates the final representation, then computes the patch
// that preserves protected identity at the revision that was authorized.
func tenantMergePatch(existing metav1.Object, body []byte) ([]byte, []byte, error) {
	original, err := json.Marshal(existing)
	if err != nil {
		return nil, nil, err
	}
	merged, err := jsonpatch.MergePatch(original, body)
	if err != nil {
		return nil, nil, err
	}
	desired, err := preserveTenantIdentity(merged, existing, nil)
	if err != nil {
		return nil, nil, err
	}
	// Only rewrite metadata. Forward the caller's other fields verbatim, including
	// an explicit resume of a drained Job whose suspended field is already false.
	var before, after struct {
		Metadata json.RawMessage `json:"metadata"`
	}
	if err := json.Unmarshal(original, &before); err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(desired, &after); err != nil {
		return nil, nil, err
	}
	delta, err := jsonpatch.CreateMergePatch(before.Metadata, after.Metadata)
	if err != nil {
		return nil, nil, err
	}
	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(delta, &metadata); err != nil {
		return nil, nil, err
	}
	var protected map[string]json.RawMessage
	if err := json.Unmarshal(after.Metadata, &protected); err != nil {
		return nil, nil, err
	}
	metadata["uid"] = protected["uid"]
	metadata["resourceVersion"] = protected["resourceVersion"]
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(body, &patch); err != nil {
		return nil, nil, err
	}
	if patch == nil {
		return nil, nil, fmt.Errorf("expected a resource patch object")
	}
	patch["metadata"], err = json.Marshal(metadata)
	if err != nil {
		return nil, nil, err
	}
	out, err := json.Marshal(patch)
	return out, desired, err
}

// validateTaskUnsuspendNamespace rejects unsuspending a Task whose Cluster is
// cordoned, draining, or delisted. Unsuspending such a Task would let the data
// plane resume a workload on a cluster that is being taken offline, bypassing
// the scheduling-intent boundary that Cordon, Drain, and Delist establish.
func (g *Gateway) validateTaskUnsuspendNamespace(ctx context.Context, task *rlarkiov1alpha1.Task, namespace, lang string) error {
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list Clusters for Task namespace %q: %w", namespace, err)
	}
	for _, cluster := range clusters.Items {
		if cluster.Spec.AgentNamespace != namespace {
			continue
		}
		modeAccepted := cluster.Spec.EffectiveManagementMode() == rlarkiov1alpha1.ClusterManagementModeClusterAgent
		if task != nil && task.Spec.Runtime.Kind == "Docker" && task.Spec.Workload.Kind == "rlinf.io/universal-pod" && task.Spec.Workload.Version == "v1" && task.Spec.Workload.Carrier.Type == "rlinf.io/universal-pod" && task.Spec.Workload.Carrier.Version == "v1" {
			modeAccepted = cluster.Spec.EffectiveManagementMode() == rlarkiov1alpha1.ClusterManagementModeNodeOnly
		}
		if !modeAccepted || cluster.Spec.Cordoned || cluster.Spec.Draining || cluster.Spec.Delisted {
			return errors.New(localizedMessage(lang,
				fmt.Sprintf("集群 %q 不接受恢复任务", cluster.Name),
				fmt.Sprintf("cluster %q does not accept unsuspending tasks", cluster.Name)))
		}
	}
	return nil
}

// validateJobPlacement rejects creating or starting a Job when no Node
// selected by a task template can accept new workloads. The filter mirrors
// what the Job controller applies when resolving a Task namespace: cluster
// health, node schedulability (the Schedulable condition), and node
// capability (runtime + workload kind). A Job that the controller would
// never dispatch would otherwise stay Pending forever, so rejecting at the
// create and start entry points turns that silent wait into an immediate
// error.
func (g *Gateway) validateJobPlacement(ctx context.Context, job *rlarkiov1alpha1.Job, grants map[string]bool, lang string) error {
	err := nodeplacement.ValidateJobWithGrants(ctx, g.kubeClient, job, grants)
	var placement *nodeplacement.JobPlacementError
	if !errors.As(err, &placement) {
		return err
	}
	var chinese string
	selector := formatNodeSelector(placement.Selector)
	switch placement.Reason {
	case "ambiguousDockerNode":
		chinese = fmt.Sprintf("Docker 任务模板 %q 在目标命名空间匹配了 %d 个可用节点，请收窄选择条件至一个节点", placement.Task, placement.Matched)
	case "nocluster":
		chinese = fmt.Sprintf("任务使用的节点 %s 不属于任何可用集群", placement.Node)
	case "unschedulable":
		chinese = fmt.Sprintf("任务使用的节点 %s 当前不可调度", placement.Node)
	case "unsupported":
		chinese = fmt.Sprintf("任务模板 %q 无法在节点 %s 上运行", placement.Task, placement.Node)
		if placement.Message.ZH != "" {
			chinese += "：" + placement.Message.ZH
		}
	case "unavailable":
		chinese = fmt.Sprintf("任务使用的节点 %s 所在集群 %s 不可用或已下架", placement.Node, placement.Cluster)
	case "unreported":
		chinese = fmt.Sprintf("任务模板 %q 的节点选择无法判定：本租户有 %d 个节点（%s）未上报 status.observedNodeLabels，通常是 Node CRD 未升级或数据面 Agent 尚未上报；请执行 \"rlarkadm upgrade\" 升级 CRD 后重试",
			placement.Task, len(placement.Nodes), strings.Join(placement.Nodes, ", "))
	case "nomatch":
		chinese = fmt.Sprintf("任务模板 %q 的 nodeSelector %s 未匹配到任何节点：本租户候选节点 %d 个，匹配 0 个；请核对 nodeSelector 与节点标签",
			placement.Task, selector, placement.Candidates)
	case "excluded":
		chinese = fmt.Sprintf("任务模板 %q 的 nodeSelector %s 匹配到 %d 个节点（%s），但都被 Pod 原生约束（nodeName、host 标签、资源、GPU 或亲和性）排除；请检查 Pod 模板的资源与亲和性设置",
			placement.Task, selector, placement.Matched, strings.Join(placement.Nodes, ", "))
	default:
		return err
	}
	return errors.New(localizedMessage(lang, chinese, err.Error()))
}

func respondJobStartPlacementError(c *gin.Context, err error) {
	if errors.Is(err, nodeplacement.ErrReadPlacementState) {
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, err.Error())
		return
	}
	respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
}

// formatNodeSelector renders a nodeSelector as a stable, sorted key=value list
// so placement errors read the same regardless of map iteration order.
func formatNodeSelector(selector map[string]string) string {
	parts := make([]string, 0, len(selector))
	for key, value := range selector {
		parts = append(parts, key+"="+value)
	}
	sort.Strings(parts)
	return "{" + strings.Join(parts, ", ") + "}"
}

// validateTenantJobScheduling checks the workload's allocations after the
// handler authorizes its owner. A caller's platform role or other memberships
// cannot supply a scheduling grant to a Job or a Workflow child.
func (g *Gateway) validateTenantJobScheduling(c *gin.Context, job *rlarkiov1alpha1.Job) bool {
	_, ok := g.authorizeJobScheduling(c, job)
	return ok
}

// authorizeJobScheduling passes the explicit Node grants to the runtime placement check.
func (g *Gateway) authorizeJobScheduling(c *gin.Context, job *rlarkiov1alpha1.Job) (map[string]bool, bool) {
	grants, err := g.checkTenantJobScheduling(c.Request.Context(), job)
	if err != nil {
		err.respond(c)
		return nil, false
	}
	return grants, true
}

func (g *Gateway) checkTenantJobScheduling(ctx context.Context, job *rlarkiov1alpha1.Job) (map[string]bool, *tenantSchedulingError) {
	if g.tenancy == nil {
		return nil, nil
	}
	owner := coretenant.IDOf(job)
	name := job.Spec.DomainID
	if name == "" {
		name = job.Spec.Domain
	}
	if name != "" {
		domain, err := g.kubeClient.RlinfV1alpha1().Domains().Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil, tenantSchedulingForbidden("域", "Domain", name)
		}
		if err != nil {
			return nil, tenancyBindingLookupFailed(ctx, err)
		}
		if job.Spec.DomainID != "" && (domain.Spec.ID != job.Spec.DomainID || (job.Spec.Domain != "" && job.Spec.Domain != name)) {
			return nil, tenantSchedulingForbidden("域", "Domain", name)
		}
		if coretenant.IDOf(domain) != owner {
			bindings, err := g.tenancy.stores.ListUsageBindings(ctx, tenant.ListUsageBindingsOptions{
				TenantID: owner, ResourceKind: "Domain", ResourceName: name,
			})
			if err != nil {
				return nil, tenancyBindingLookupFailed(ctx, err)
			}
			if !hasSchedulingGrant(bindings, owner, "Domain", name) {
				return nil, tenantSchedulingForbidden("域", "Domain", name)
			}
		}
	}
	if len(job.Spec.Tasks) == 0 {
		return nil, nil
	}
	nodes, err := g.kubeClient.RlinfV1alpha1().Nodes(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, tenancyBindingLookupFailed(ctx, err)
	}
	// Read grants directly for admissions. Revocation must be visible even
	// when a read-only listing still has an entry in its short-lived cache.
	grants, err := g.tenancy.stores.NodeSchedulingGrants(ctx, owner)
	if err != nil {
		return nil, tenancyBindingLookupFailed(ctx, err)
	}
	counts := make(map[string]int, len(nodes.Items))
	for i := range nodes.Items {
		counts[nodes.Items[i].Name]++
	}
	for i := range job.Spec.Tasks {
		template := &job.Spec.Tasks[i]
		selector := template.Placement.NodeSelector
		if err := nodemetadata.ValidateSelector(selector); err != nil {
			return nil, &tenantSchedulingError{status: http.StatusBadRequest, code: CodeInvalidArgument, zh: err.Error(), en: err.Error()}
		}
		matched := false
		for j := range nodes.Items {
			node := &nodes.Items[j]
			if !gatewayNodeMatchesSelector(node, selector) {
				continue
			}
			if grants[node.Name] && counts[node.Name] == 1 {
				matched = true
				continue
			}
			// Automatic placement can skip unavailable candidates. An explicit
			// selector must not include a Node outside the allocation.
			if len(selector) > 0 {
				return nil, tenantSchedulingForbidden("节点选择器", "Node selector", formatNodeSelector(selector))
			}
		}
		if !matched {
			return nil, tenantSchedulingForbidden("节点选择器", "Node selector", formatNodeSelector(selector))
		}
	}
	return grants, nil
}

func hasSchedulingGrant(bindings []tenant.UsageBinding, owner, kind, name string) bool {
	now := time.Now()
	for _, b := range bindings {
		if b.TenantID == owner && b.ResourceKind == kind && b.ResourceName == name &&
			(b.ExpiresAt == nil || b.ExpiresAt.After(now)) && slices.Contains(b.AllowedOperations, tenant.BindingOperationSchedule) {
			return true
		}
	}
	return false
}

type tenantSchedulingError struct {
	status       int
	code, zh, en string
	details      map[string]any
}

func (e *tenantSchedulingError) Error() string { return e.en }

func (e *tenantSchedulingError) respond(c *gin.Context) {
	respondErrorWithDetails(c, e.status, e.code, localizedMessage(requestLanguage(c), e.zh, e.en), e.details)
}

func tenantSchedulingForbidden(kindZh, kindEn, name string) *tenantSchedulingError {
	return &tenantSchedulingError{
		status: http.StatusForbidden, code: CodeForbidden,
		zh:      fmt.Sprintf("%s %s 未分配给当前租户或未授予调度权限", kindZh, name),
		en:      fmt.Sprintf("%s %s is not allocated to the current tenant or does not grant schedule permission", kindEn, name),
		details: map[string]any{"resource": kindEn, "name": name, "requiredOperation": tenant.BindingOperationSchedule},
	}
}

func tenancyBindingLookupFailed(ctx context.Context, err error) *tenantSchedulingError {
	log.FromContext(ctx).Error(err, "read tenant usage bindings")
	return &tenantSchedulingError{
		status: http.StatusServiceUnavailable, code: CodeServiceUnavailable,
		zh: "暂时无法读取资源分配信息，请稍后重试", en: "resource allocation is temporarily unavailable, please retry later",
	}
}

// gatewayNodeMatchesSelector reports whether a Node's observed labels or
// administrator-maintained annotations satisfy every entry in selector. Each selector value may be a comma-separated list;
// the Node matches if its observed label equals any one of the listed values.
// Uses status.observedNodeLabels rather than metadata.labels because the
// management Node CR only carries RLark-owned system labels in metadata.labels.
func gatewayNodeMatchesSelector(node *rlarkiov1alpha1.Node, selector map[string]string) bool {
	matched, err := nodemetadata.MatchesSelector(node, selector)
	return err == nil && matched
}

// Ray workers resolve the head by an alias published on the Job network.
// The Job controller also treats a legacy empty workload kind as Ray.
func hasDistributedRayTasks(tasks []rlarkiov1alpha1.JobTaskTemplate) bool {
	count := 0
	for i := range tasks {
		kind := tasks[i].Workload.Kind
		if kind == "" || kind == taskapi.WorkloadTypeRay {
			count++
			if count == 2 {
				return true
			}
		}
	}
	return false
}

func tenantNetworkPending() *tenantSchedulingError {
	return &tenantSchedulingError{
		status: http.StatusConflict, code: CodeResourceConflict,
		zh:      "租户默认网络域尚未就绪，请稍后重试。如持续失败，请联系管理员检查网络域配置。",
		en:      "The tenant default network is not ready. Retry shortly. If the problem persists, ask an administrator to check the network configuration.",
		details: map[string]any{"reason": "tenant_domain_not_ready"},
	}
}

func (g *Gateway) tenantDefaultDomain(ctx context.Context, job *rlarkiov1alpha1.Job, spec *rlarkiov1alpha1.JobSpec) (string, *tenantSchedulingError) {
	if g.tenancy == nil {
		return "", nil
	}
	owner := coretenant.IDOf(job)
	poolConfigured := g.config.TenantDomainPoolCIDR != ""
	// The platform network is reserved for operations. An unlabelled legacy
	// Job is not proof of ownership by the built-in tenant.
	if owner == coretenant.DefaultID && (!poolConfigured || job.Labels[coretenant.IDLabel] != owner) {
		return "", nil
	}
	t, err := g.tenancy.stores.GetTenant(ctx, owner)
	if err != nil {
		log.FromContext(ctx).Error(err, "read tenant network")
		return "", &tenantSchedulingError{status: http.StatusServiceUnavailable, code: CodeServiceUnavailable,
			zh: "暂时无法读取租户网络域，请稍后重试", en: "The tenant network is temporarily unavailable. Retry shortly."}
	}
	id, _ := t.Settings["defaultDomain"].(string)
	if id != "dm-default-"+owner {
		id = ""
	}
	if !poolConfigured {
		return id, nil
	}
	// Every Job can use a ready network. Only distributed Ray Jobs depend
	// on it for discovery and must wait for provisioning.
	var pending *tenantSchedulingError
	if hasDistributedRayTasks(spec.Tasks) {
		pending = tenantNetworkPending()
	}
	// A failed reconciliation may leave the old ID in settings.
	if id == "" || !apimeta.IsStatusConditionTrue(t.Conditions, "DefaultDomainReady") {
		return "", pending
	}
	// Automatic selection requires an owned, live Domain. An allocation or
	// an unlabelled legacy object must never select another tenant's network.
	d, err := g.kubeClient.RlinfV1alpha1().Domains().Get(ctx, id, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return "", tenancyBindingLookupFailed(ctx, err)
	}
	if err != nil || d.Spec.ID != id || d.Labels[coretenant.IDLabel] != owner || d.DeletionTimestamp != nil {
		return "", pending
	}
	return id, nil
}

// The console does not submit a network choice. Preserve the authorized
// instance's network, or use the same ready tenant default as Job creation.
// Scheduling admission checks the resulting reference before either write.
func (g *Gateway) resolveEditedJobDomain(ctx context.Context, existing *rlarkiov1alpha1.Job, spec *rlarkiov1alpha1.JobSpec) error {
	if spec.DomainID == "" && spec.Domain == "" {
		spec.DomainID, spec.Domain = existing.Spec.DomainID, existing.Spec.Domain
		if spec.DomainID == "" && spec.Domain == "" {
			id, err := g.tenantDefaultDomain(ctx, existing, spec)
			if err != nil {
				return err
			}
			spec.DomainID = id
		}
	}
	if spec.DomainID != "" {
		if tenant.ValidateID(tenant.DomainIDPrefix, spec.DomainID) != nil {
			return apierrors.NewBadRequest("invalid domain id")
		}
		spec.Domain = spec.DomainID
	}
	return nil
}

// resolveJobDomainForCreate translates canonical references into the legacy
// lookup key for older readers. Legacy Domains keep their existing references.
func (g *Gateway) resolveJobDomainForCreate(c *gin.Context, job *rlarkiov1alpha1.Job) bool {
	ctx := c.Request.Context()
	id := job.Spec.DomainID
	legacy := job.Spec.Domain
	if id == "" && legacy == "" {
		var err *tenantSchedulingError
		id, err = g.tenantDefaultDomain(ctx, job, &job.Spec)
		if err != nil {
			err.respond(c)
			return false
		}
	}
	if id != "" && tenant.ValidateID(tenant.DomainIDPrefix, id) != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "invalid domain id")
		return false
	}
	if id == "" && tenant.ValidateID(tenant.DomainIDPrefix, legacy) != nil {
		return true
	}
	name := id
	if name == "" {
		name = legacy
	}
	scope, ok := g.tenantScopeFor(c, "domains")
	if !ok {
		return false
	}
	domain, err := g.kubeClient.RlinfV1alpha1().Domains().Get(ctx, name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		respondKubeError(c, "failed to read the referenced Domain", err)
		return false
	}
	if domain == nil || apierrors.IsNotFound(err) || !scope.allowsResource("domains", name, coretenant.IDOf(domain)) ||
		(id != "" && domain.Spec.ID != id) {
		respondError(c, http.StatusBadRequest, CodeInvalidArgument, "unknown domain reference")
		return false
	}
	if id != "" && legacy != "" && legacy != domain.Name {
		c.Header("Warning", `299 RLark "spec.domainId selects the network; spec.domain is derived from it"`)
	}
	job.Spec.DomainID = domain.Spec.ID
	job.Spec.Domain = domain.Name
	return true
}

func (g *Gateway) handleKubeCreate(resource string) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, ok := g.accessors[resource]
		if !ok {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "unknown resource: "+resource)
			return
		}

		ctx := c.Request.Context()
		namespace := c.Query("namespace")

		if isNamespacedResource(resource) && namespace == "" {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest,
				"namespace query parameter is required for namespaced resource: "+resource)
			return
		}

		bodyBytes, err := io.ReadAll(c.Request.Body)
		if err != nil {
			respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
			return
		}
		if !enforceSpecQuotas(c, resource, bodyBytes) {
			return
		}
		if resource == "domains" {
			var domain rlarkiov1alpha1.Domain
			if err := json.Unmarshal(bodyBytes, &domain); err != nil || domain.Spec.ID != "" {
				respondError(c, http.StatusBadRequest, CodeInvalidArgument, "domain id is generated by the server")
				return
			}
			scope, ok := g.tenantScopeFor(c, resource)
			if !ok {
				return
			}
			id := tenant.NewID(tenant.DomainIDPrefix)
			if domain.Annotations == nil {
				domain.Annotations = map[string]string{}
			}
			if domain.Name != "" {
				domain.Annotations["rlark.io/display-name"] = domain.Name
			}
			domain.Name = id
			domain.Spec.ID = id
			createdBy, username, ok := g.resolveCreatorIdentity(c)
			if !ok {
				return
			}
			delete(domain.Annotations, coretenant.CreatedByAnnotation)
			delete(domain.Annotations, coretenant.CreatedByUsernameAnnotation)
			coretenant.SetIdentity(&domain, scope.writeTenant(), createdBy, username)
			bodyBytes, err = json.Marshal(&domain)
			if err != nil {
				respondCreateError(c, err)
				return
			}
		}
		if !g.admitDirectTask(c, resource) {
			return
		}
		if resource == "tasks" {
			var task rlarkiov1alpha1.Task
			if err := json.Unmarshal(bodyBytes, &task); err != nil {
				respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
				return
			}
			if err := g.validateTaskCreateNamespace(ctx, &task, namespace, requestLanguage(c)); err != nil {
				respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
				return
			}
		}
		if isTenantResource(resource) {
			scope, ok := g.tenantScopeFor(c, resource)
			if !ok {
				return
			}
			// The tenant is taken from the authenticated identity. An explicit
			// tenant in the body is honoured only inside the caller scope, and
			// a tenant outside it is refused rather than silently rewritten, so
			// that the caller is not told the object was created where asked.
			tenantID := scope.writeTenant()
			if requested := requestedTenantID(bodyBytes); requested != "" {
				if !scope.allows(requested) {
					respondErrorWithDetails(c, http.StatusForbidden, CodeForbidden, "tenant is outside the caller scope", map[string]any{
						"tenant": requested,
					})
					return
				}
				tenantID = requested
			}
			if _, err := g.tenants.Get(ctx, tenantID); err != nil {
				respondErrorWithDetails(c, http.StatusBadRequest, CodeInvalidRequest, err.Error(), map[string]any{
					"tenant": tenantID,
				})
				return
			}
			if !g.validateWorkloadSSH(c, resource, tenantID, bodyBytes, nil, false) {
				return
			}
			createdBy, createdByUsername, ok := g.resolveCreatorIdentity(c)
			if !ok {
				return
			}
			bodyBytes, err = prepareTenantResourceForCreate(bodyBytes, tenantID, createdBy, createdByUsername)
			if err != nil {
				respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
				return
			}
		}
		if !g.validateWorkflowScheduling(c, resource, bodyBytes) {
			return
		}
		if resource == "jobs" {
			bodyBytes, err = prepareJobForCreate(bodyBytes)
			if err != nil {
				respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
				return
			}
			// A Job created running starts immediately, so its placement has to be
			// usable now. A suspended Job is only a template and may be started
			// later, when the placement is validated again.
			var job rlarkiov1alpha1.Job
			if err := json.Unmarshal(bodyBytes, &job); err != nil {
				respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
				return
			}
			if !g.resolveJobDomainForCreate(c, &job) {
				return
			}
			bodyBytes, err = json.Marshal(&job)
			if err != nil {
				respondCreateError(c, err)
				return
			}
			grants, ok := g.authorizeJobScheduling(c, &job)
			if !ok {
				return
			}
			if !job.Spec.Suspended {
				if err := g.validateJobPlacement(ctx, &job, grants, requestLanguage(c)); err != nil {
					respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
					return
				}
			}
		}
		if resource == "upgradejobs" {
			bodyBytes, err = prepareUpgradeJobForCreate(bodyBytes)
			if err != nil {
				respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
				return
			}
		}

		result, err := a.create(ctx, namespace, bodyBytes)
		if err != nil {
			respondCreateError(c, err)
			return
		}
		if job, ok := result.(*rlarkiov1alpha1.Job); ok {
			g.recordJobImages(job)
		}
		c.JSON(http.StatusCreated, result)
	}
}

// respondCreateError reports a failed write. A body that the typed client cannot
// decode is the caller's fault, so it must not be reported as a server error.
func respondCreateError(c *gin.Context, err error) {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return
	}
	respondKubeError(c, err.Error(), err)
}

var errCoreArchiveLookup = errors.New("core archive lookup for write")

type writeRequest struct {
	body    []byte
	replace bool
	edit    bool
}

func (g *Gateway) authorizedObjectForWrite(c *gin.Context, resource, namespace, name string, body []byte, edit bool) (*writeTarget, bool) {
	scope, ok := g.tenantWriteScope(c, resource, isTenantResource(resource))
	if !ok {
		return nil, false
	}
	request := writeRequest{body: body, replace: c.Request.Method == http.MethodPut, edit: edit}
	obj, err := g.getForWrite(c.Request.Context(), scope, resource, namespace, name, request)
	if err != nil {
		respondWriteLookupError(c, err)
		return nil, false
	}
	return obj, true
}

func respondWriteLookupError(c *gin.Context, err error) {
	var quota *specQuotaError
	var scheduling *tenantSchedulingError
	switch {
	case errors.As(err, &scheduling):
		scheduling.respond(c)
	case errors.Is(err, errCoreArchiveLookup):
		coreArchiveError(c, err)
	case errors.As(err, &quota):
		respondSpecQuotaError(c, quota)
	default:
		respondKubeError(c, err.Error(), err)
	}
}

func jobWriteMetadata(name string, body []byte) (*metav1.PartialObjectMetadata, error) {
	var request *metav1.PartialObjectMetadata
	if err := json.Unmarshal(body, &request); err != nil || request == nil || (request.Name != "" && request.Name != name) {
		return nil, apierrors.NewBadRequest("invalid Job body")
	}
	return request, nil
}

func checkJobPreconditions(request *metav1.PartialObjectMetadata, existing metav1.Object) error {
	if request != nil && ((request.UID != "" && request.UID != existing.GetUID()) || (request.ResourceVersion != "" && request.ResourceVersion != existing.GetResourceVersion())) {
		return apierrors.NewConflict(rlarkiov1alpha1.GroupVersion.WithResource("jobs").GroupResource(), existing.GetName(), errors.New("job has changed; refresh before retrying"))
	}
	return nil
}

type writeTarget struct {
	metav1.Object
	// Only start and writes following a restore may retry against the original
	// live Job. Ordinary PUT and PATCH retain their caller preconditions.
	retryBase *rlarkiov1alpha1.Job
}

// getForWrite checks the caller's scope before checking live preconditions or restoring an archived Job.
func (g *Gateway) getForWrite(ctx context.Context, scope tenantScope, resource, namespace, name string, write writeRequest) (*writeTarget, error) {
	existing, err := g.accessors[resource].get(ctx, namespace, name, metav1.GetOptions{})
	if err == nil {
		obj, ok := existing.(metav1.Object)
		if !ok {
			return nil, errors.New("resource metadata is unavailable")
		}
		if err := scope.checkObject(resource, obj); err != nil {
			return nil, err
		}
		if resource == "jobs" {
			request, err := jobWriteMetadata(name, write.body)
			if err != nil {
				return nil, err
			}
			if err := checkJobPreconditions(request, obj); err != nil {
				return nil, err
			}
		}
		return &writeTarget{Object: obj}, nil
	}
	if resource != "jobs" || !apierrors.IsNotFound(err) || g.archiveClient == nil || !g.isArchiveResource(resource) {
		return nil, err
	}
	if quotaErr := validateSpecQuotas(resource, write.body); quotaErr != nil {
		return nil, quotaErr
	}
	request, err := jobWriteMetadata(name, write.body)
	if err != nil {
		return nil, err
	}
	job, err := g.restoreArchivedJob(ctx, scope, name, request, write)
	if err != nil {
		return nil, err
	}
	return &writeTarget{Object: job, retryBase: job}, nil
}

// jobReplayMetadata returns nil for invalid input, explicit status, or null metadata.
func jobReplayMetadata(body []byte) map[string]json.RawMessage {
	var fields struct {
		Status   json.RawMessage
		Metadata map[string]json.RawMessage
	}
	fields.Metadata = map[string]json.RawMessage{} // distinguish omitted metadata from a null merge patch
	if json.Unmarshal(body, &fields) != nil || fields.Status != nil {
		return nil
	}
	return fields.Metadata
}

func canReplayJobUpdate(body []byte) bool {
	// Job PUT rebuilds lifecycle metadata from the live object, not the request.
	return jobReplayMetadata(body) != nil
}

func canReplayJobPatch(body []byte) bool {
	metadata := jobReplayMetadata(body)
	if metadata == nil {
		return false
	}
	for k := range metadata {
		switch k {
		case "name", "namespace", "uid", "resourceVersion", "labels", "annotations":
		default:
			return false
		}
	}
	return true
}

const maxJobWriteAttempts = 5

func (t *writeTarget) canRetryConflict(ctx context.Context, attempt int, err error) bool {
	return t != nil && t.retryBase != nil && attempt < maxJobWriteAttempts && apierrors.IsConflict(err) && ctx.Err() == nil
}

// retryConflict advances only the live write precondition. The caller must rebuild
// the body and repeat admission against the refreshed object, never repeat Restore.
func (t *writeTarget) retryConflict(ctx context.Context, a *resourceAccessor, attempt int, writeErr error) error {
	// Give controller writes time to settle before reading the next version.
	select {
	case <-ctx.Done():
		return writeErr
	case <-time.After((10 * time.Millisecond) << (attempt - 1)):
	}
	base := t.retryBase
	obj, err := a.get(ctx, base.Namespace, base.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	live, ok := obj.(*rlarkiov1alpha1.Job)
	if !ok || live == nil {
		return writeErr
	}
	if coretenant.IDOf(live) != coretenant.IDOf(base) {
		return apierrors.NewNotFound(rlarkiov1alpha1.GroupVersion.WithResource("jobs").GroupResource(), base.Name)
	}
	if base.UID == "" || live.UID != base.UID || live.DeletionTimestamp != nil || live.ResourceVersion == "" || live.ResourceVersion == t.GetResourceVersion() {
		return writeErr
	}
	// Ignore only controller progress; even a concurrent edit to a different
	// user label or annotation is not grounds to rebase a full PUT.
	meta := live.ObjectMeta
	meta.ResourceVersion, meta.Finalizers, meta.ManagedFields = base.ResourceVersion, base.Finalizers, base.ManagedFields
	if !apiequality.Semantic.DeepEqual(meta, base.ObjectMeta) || !apiequality.Semantic.DeepEqual(live.Spec, base.Spec) {
		return writeErr
	}
	t.Object = live
	return nil
}

// Parse only mergeMetadata: URL.Query silently drops pairs with invalid escapes,
// which would otherwise turn a malformed merge request into a replacement.
func jobMergeMetadata(rawQuery string) (bool, error) {
	var seen, merge bool
	for pair := range strings.SplitSeq(rawQuery, "&") {
		key, raw, _ := strings.Cut(pair, "=")
		if key, _ := url.QueryUnescape(key); key != "mergeMetadata" {
			continue
		}
		value, err := url.QueryUnescape(raw)
		if seen || err != nil || (value != "true" && value != "false") {
			return false, invalidParam("mergeMetadata", "expected a single true or false value")
		}
		seen, merge = true, value == "true"
	}
	return merge, nil
}

func (g *Gateway) handleKubeUpdate(resource string) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, ok := g.accessors[resource]
		if !ok {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "unknown resource: "+resource)
			return
		}

		ctx := c.Request.Context()
		name := c.Param("name")
		namespace := c.Query("namespace")

		if isNamespacedResource(resource) && namespace == "" {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest,
				"namespace query parameter is required for namespaced resource: "+resource)
			return
		}

		var mergeMetadata bool
		if resource == "jobs" {
			var err error
			mergeMetadata, err = jobMergeMetadata(c.Request.URL.RawQuery)
			if err != nil {
				respondInvalidQueryParam(c, err)
				return
			}
		}
		input, err := io.ReadAll(c.Request.Body)
		if err != nil {
			respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
			return
		}
		var startedJob *rlarkiov1alpha1.Job
		var startedTask *rlarkiov1alpha1.Task
		if !g.admitDirectTask(c, resource) {
			return
		}
		var target *writeTarget
		if isTenantScopedResource(resource) {
			target, ok = g.authorizedObjectForWrite(c, resource, namespace, name, input, mergeMetadata)
			if !ok {
				return
			}
		}
		var result any
		for attempt := 1; ; attempt++ {
			bodyBytes := input
			if target != nil {
				existing := target.Object
				var replacementMeta *metav1.ObjectMeta
				if job, ok := existing.(*rlarkiov1alpha1.Job); ok {
					replacementMeta = job.ObjectMeta.DeepCopy()
					// Only the edit form overlays its fields. An ordinary PUT replaces both maps.
					if !mergeMetadata {
						replacementMeta.Labels, replacementMeta.Annotations = nil, nil
					}
				}
				bodyBytes, err = preserveTenantIdentity(bodyBytes, existing, replacementMeta)
				if err != nil {
					respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
					return
				}
				if isTenantResource(resource) && !g.validateWorkloadSSH(c, resource, coretenant.IDOf(existing), bodyBytes, existing, false) {
					return
				}
				// Reject unsuspending a Task whose Cluster is cordoned, draining, or
				// delisted. The existing Task is fetched above for tenant
				// authorization, so its current Spec.Suspended is authoritative.
				if resource == "tasks" {
					existingTask, ok := any(existing).(*rlarkiov1alpha1.Task)
					if !ok {
						respondError(c, http.StatusInternalServerError, CodeInternalError, "task is unavailable")
						return
					}
					var incoming rlarkiov1alpha1.Task
					if err := json.Unmarshal(bodyBytes, &incoming); err != nil {
						respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
						return
					}
					if existingTask.Spec.Suspended && !incoming.Spec.Suspended {
						if err := g.validateTaskUnsuspendNamespace(ctx, existingTask, namespace, requestLanguage(c)); err != nil {
							respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
							return
						}
						startedTask = existingTask
					}
				}
				// Reject starting a Job whose selected Nodes belong to unavailable or
				// delisted Clusters, matching the placement filter the Job controller
				// applies afterwards.
				if resource == "jobs" {
					existingJob, ok := any(existing).(*rlarkiov1alpha1.Job)
					if !ok {
						respondError(c, http.StatusInternalServerError, CodeInternalError, "job is unavailable")
						return
					}
					var incoming rlarkiov1alpha1.Job
					if err := json.Unmarshal(bodyBytes, &incoming); err != nil {
						respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
						return
					}
					if mergeMetadata && g.tenancy != nil {
						if err := g.resolveEditedJobDomain(ctx, existingJob, &incoming.Spec); err != nil {
							respondWriteLookupError(c, err)
							return
						}
						bodyBytes, err = json.Marshal(&incoming)
						if err != nil {
							respondCreateError(c, err)
							return
						}
					}
					grants, ok := g.authorizeJobScheduling(c, &incoming)
					if !ok {
						return
					}
					if existingJob.Spec.Suspended && !incoming.Spec.Suspended {
						if err := g.validateJobPlacement(ctx, &incoming, grants, requestLanguage(c)); err != nil {
							respondJobStartPlacementError(c, err)
							return
						}
						startedJob = existingJob
					}
				}
			}

			if !g.validateWorkflowScheduling(c, resource, bodyBytes) {
				return
			}
			if !enforceSpecQuotas(c, resource, bodyBytes) {
				return
			}
			result, err = a.update(ctx, namespace, name, bodyBytes)
			if err == nil {
				break
			}
			if target.canRetryConflict(ctx, attempt, err) && canReplayJobUpdate(input) {
				err = target.retryConflict(ctx, a, attempt, err)
			}
			if err != nil {
				respondCreateError(c, err)
				return
			}
		}
		// A Job or Task a cluster or node drain stopped keeps its marker across
		// uncordon and undrain. An explicit unsuspend is the resume action, so
		// release the markers once the stored object accepted the new desired state.
		if startedJob != nil {
			if err := g.clearClusterDrainStopsForJob(ctx, startedJob); err != nil {
				respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
				return
			}
			if err := g.clearNodeDrainStopsForJob(ctx, startedJob); err != nil {
				respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
				return
			}
		}
		if startedTask != nil {
			if err := clearClusterDrainStop(ctx, g.kubeClient, startedTask); err != nil {
				respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
				return
			}
			if err := clearNodeDrainStop(ctx, g.kubeClient, startedTask); err != nil {
				respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
				return
			}
		}
		c.JSON(http.StatusOK, result)
	}
}

func (g *Gateway) handleKubePatch(resource string) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, ok := g.accessors[resource]
		if !ok {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "unknown resource: "+resource)
			return
		}

		ctx := c.Request.Context()
		name := c.Param("name")
		namespace := c.Query("namespace")

		if isNamespacedResource(resource) && namespace == "" {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest,
				"namespace query parameter is required for namespaced resource: "+resource)
			return
		}

		input, err := io.ReadAll(c.Request.Body)
		if err != nil {
			respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
			return
		}
		if !g.admitDirectTask(c, resource) {
			return
		}
		var startedJob *rlarkiov1alpha1.Job
		var startedTask *rlarkiov1alpha1.Task
		var target *writeTarget
		if isTenantScopedResource(resource) {
			target, ok = g.authorizedObjectForWrite(c, resource, namespace, name, input, false)
			if !ok {
				return
			}
		}
		var result any
		for attempt := 1; ; attempt++ {
			bodyBytes := input
			if target != nil {
				existing := target.Object
				var merged []byte
				bodyBytes, merged, err = tenantMergePatch(existing, bodyBytes)
				if err != nil {
					respondError(c, 400, CodeInvalidRequestBody, "invalid resource patch")
					return
				}
				if !enforceSpecQuotas(c, resource, merged) || !g.validateWorkflowScheduling(c, resource, merged) {
					return
				}
				var patch map[string]any
				if err = json.Unmarshal(bodyBytes, &patch); err != nil {
					respondError(c, 400, CodeInvalidRequestBody, "invalid patch")
					return
				}
				if isTenantResource(resource) && patch["spec"] != nil && !g.validateWorkloadSSH(c, resource, coretenant.IDOf(existing), bodyBytes, existing, true) {
					return
				}
				var incoming rlarkiov1alpha1.Job
				var grants map[string]bool
				if resource == "jobs" {
					if err := json.Unmarshal(merged, &incoming); err != nil {
						respondError(c, 400, CodeInvalidRequestBody, "invalid Job")
						return
					}
					// A stop-only patch must remain possible after allocation loss.
					spec, _ := patch["spec"].(map[string]any)
					stopOnly := len(spec) == 1 && spec["suspended"] == true && len(patch) == 2 && patch["metadata"] != nil
					if !stopOnly {
						grants, ok = g.authorizeJobScheduling(c, &incoming)
						if !ok {
							return
						}
					}
				}
				// Reject unsuspending a Task whose Cluster is cordoned, draining, or
				// delisted. A merge patch sets spec.suspended only when the caller
				// intends to change it; fetch the current Task to distinguish an
				// actual unsuspend from a no-op write of the existing value.
				if resource == "tasks" {
					if spec, ok := patch["spec"].(map[string]any); ok {
						if suspended, ok := spec["suspended"].(bool); ok && !suspended {
							existingTask, ok := any(existing).(*rlarkiov1alpha1.Task)
							if ok && existingTask.Spec.Suspended {
								if err := g.validateTaskUnsuspendNamespace(ctx, existingTask, namespace, requestLanguage(c)); err != nil {
									respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
									return
								}
								startedTask = existingTask
							}
						}
					}
				}
				// Reject starting a Job whose selected Nodes belong to unavailable or
				// delisted Clusters. Restart is expressed as this patch, so the guard
				// has to cover it as well as POST /jobs/:name/start.
				if existingJob, ok := existing.(*rlarkiov1alpha1.Job); resource == "jobs" && ok && !incoming.Spec.Suspended {
					// Inspect the merged state: removing suspended via merge-patch null
					// also changes a paused Job to runnable. An explicit false can
					// additionally resume a drained Job that was never suspended.
					spec, _ := patch["spec"].(map[string]any)
					suspended, explicit := spec["suspended"].(bool)
					if existingJob.Spec.Suspended || (explicit && !suspended) {
						stoppedByClusterDrain, checkErr := g.jobHasClusterDrainStops(ctx, existingJob)
						if checkErr != nil {
							respondError(c, http.StatusInternalServerError, CodeInternalError, checkErr.Error())
							return
						}
						stoppedByNodeDrain, checkErr := g.jobHasNodeDrainStops(ctx, existingJob)
						if checkErr != nil {
							respondError(c, http.StatusInternalServerError, CodeInternalError, checkErr.Error())
							return
						}
						if existingJob.Spec.Suspended || stoppedByClusterDrain || stoppedByNodeDrain {
							if err := g.validateJobPlacement(ctx, &incoming, grants, requestLanguage(c)); err != nil {
								respondJobStartPlacementError(c, err)
								return
							}
						}
						startedJob = existingJob
					}
				}
			}

			if !enforceSpecQuotas(c, resource, bodyBytes) {
				return
			}
			result, err = a.patch(ctx, namespace, name, bodyBytes)
			if err == nil {
				break
			}
			if target.canRetryConflict(ctx, attempt, err) && canReplayJobPatch(input) {
				err = target.retryConflict(ctx, a, attempt, err)
			}
			if err != nil {
				respondCreateError(c, err)
				return
			}
		}
		// A Job or Task a cluster drain stopped keeps its marker across uncordon.
		// An explicit unsuspend is the resume action, so release the marker once the
		// patch accepted the new desired state.
		if startedJob != nil {
			if err := g.clearClusterDrainStopsForJob(ctx, startedJob); err != nil {
				respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
				return
			}
			if err := g.clearNodeDrainStopsForJob(ctx, startedJob); err != nil {
				respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
				return
			}
		}
		if startedTask != nil {
			if err := clearClusterDrainStop(ctx, g.kubeClient, startedTask); err != nil {
				respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
				return
			}
			if err := clearNodeDrainStop(ctx, g.kubeClient, startedTask); err != nil {
				respondError(c, http.StatusInternalServerError, CodeInternalError, err.Error())
				return
			}
		}
		c.JSON(http.StatusOK, result)
	}
}

func (g *Gateway) handleKubeDelete(resource string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if resource == "domains" && (c.Param("name") == "default" || strings.HasPrefix(c.Param("name"), "dm-default-")) {
			respondError(c, http.StatusConflict, CodeConflict, "built-in domain is reserved")
			return
		}
		a, ok := g.accessors[resource]
		if !ok {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "unknown resource: "+resource)
			return
		}

		ctx := c.Request.Context()
		name := c.Param("name")
		namespace := c.Query("namespace")

		if isNamespacedResource(resource) && namespace == "" {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest,
				"namespace query parameter is required for namespaced resource: "+resource)
			return
		}

		opts := metav1.DeleteOptions{}
		if isTenantScopedResource(resource) {
			scope, ok := g.tenantWriteScope(c, resource, isTenantResource(resource))
			if !ok {
				return
			}
			if resource == "jobs" && g.archiveClient != nil && g.isArchiveResource(resource) {
				if err := g.deleteJobWithArchive(ctx, scope, name, a); err != nil {
					respondWriteLookupError(c, err)
					return
				}
				c.Status(http.StatusOK)
				return
			}
			obj, ok := g.authorizedObject(c, scope, resource, namespace, name)
			if !ok {
				return
			}
			uid, rv := obj.GetUID(), obj.GetResourceVersion()
			opts.Preconditions = &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}
		}
		if err := a.delete(ctx, namespace, name, opts); err != nil {
			respondKubeError(c, err.Error(), err)
			return
		}
		c.Status(http.StatusOK)
	}
}
