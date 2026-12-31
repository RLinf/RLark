package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/tenant"
)

// validBindingResourceKinds lists the infrastructure resources a usage binding
// may reference. A binding is meaningless for a tenant-owned business
// resource: those are already isolated by their tenant label.
var validBindingResourceKinds = map[string]bool{
	"Domain": true,
	"Node":   true,
	"Device": true,
}

func validBindingType(t tenant.BindingType) bool {
	return t == tenant.BindingTypeExclusive || t == tenant.BindingTypeShared
}

func validBindingOperations(ops []string) bool {
	if len(ops) == 0 {
		return true
	}
	for _, op := range ops {
		if op != tenant.BindingOperationUse && op != tenant.BindingOperationSchedule {
			return false
		}
	}
	return true
}

// handleListUsageBindings lists the usage bindings of a tenant.
func (g *Gateway) handleListUsageBindings(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityTenantRead)
	if !ok {
		return
	}
	bindings, err := g.tenancy.stores.ListUsageBindings(c.Request.Context(), tenant.ListUsageBindingsOptions{TenantID: t.ID})
	if err != nil {
		respondTenantStoreError(c, "failed to read usage bindings", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": bindings})
}

type usageBindingRequest struct {
	ResourceKind      string   `json:"resourceKind"`
	ResourceName      string   `json:"resourceName"`
	BindingType       string   `json:"bindingType"`
	AllowedOperations []string `json:"allowedOperations"`
	ExpiresAt         string   `json:"expiresAt"`
}

// handleCreateUsageBinding allocates an infrastructure resource to a tenant.
// Only the platform operator may change allocation: which tenant owns a whole
// Node is a platform decision, not a tenant-scoped one.
func (g *Gateway) handleCreateUsageBinding(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityTenantRead)
	if !ok {
		return
	}
	if c.GetString(authRoleKey) != roleAdmin {
		respondError(c, http.StatusForbidden, CodeForbidden, "only the platform operator may allocate infrastructure resources")
		return
	}
	var req usageBindingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	req.ResourceKind = strings.TrimSpace(req.ResourceKind)
	req.ResourceName = strings.TrimSpace(req.ResourceName)
	bindingType := tenant.BindingType(strings.TrimSpace(req.BindingType))
	if bindingType == "" {
		bindingType = tenant.BindingTypeShared
	}
	switch {
	case !validBindingResourceKinds[req.ResourceKind]:
		respondErrorWithDetails(c, http.StatusBadRequest, CodeInvalidArgument,
			"resourceKind must be one of Domain, Node, Device", map[string]any{"field": "resourceKind"})
		return
	case req.ResourceName == "":
		respondErrorWithDetails(c, http.StatusBadRequest, CodeInvalidArgument,
			"resourceName is required", map[string]any{"field": "resourceName"})
		return
	case !validBindingType(bindingType):
		respondErrorWithDetails(c, http.StatusBadRequest, CodeInvalidArgument,
			"bindingType must be exclusive or shared", map[string]any{"field": "bindingType"})
		return
	case !validBindingOperations(req.AllowedOperations):
		respondErrorWithDetails(c, http.StatusBadRequest, CodeInvalidArgument,
			"allowedOperations may only contain use or schedule", map[string]any{"field": "allowedOperations"})
		return
	}
	binding := tenant.UsageBinding{
		ResourceKind:      req.ResourceKind,
		ResourceName:      req.ResourceName,
		TenantID:          t.ID,
		BindingType:       bindingType,
		AllowedOperations: req.AllowedOperations,
		CreatedBy:         c.GetString(authSubjectKey),
	}
	if raw := strings.TrimSpace(req.ExpiresAt); raw != "" {
		expires, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			respondErrorWithDetails(c, http.StatusBadRequest, CodeInvalidArgument,
				"expiresAt must be an RFC 3339 timestamp", map[string]any{"field": "expiresAt"})
			return
		}
		binding.ExpiresAt = &expires
	}
	created, err := g.tenancy.stores.CreateUsageBinding(c.Request.Context(), binding)
	if err != nil {
		respondTenantStoreError(c, "failed to create usage binding", err)
		return
	}
	g.tenancy.bindings.Invalidate(t.ID)
	c.JSON(http.StatusCreated, created)
}

// handleDeleteUsageBinding releases a usage binding. Release is idempotent at
// the REST level only in the sense that a repeat answers 404: the caller must
// not treat a lost response as "still bound".
func (g *Gateway) handleDeleteUsageBinding(c *gin.Context) {
	if g.tenancy == nil {
		respondTenancyNotConfigured(c)
		return
	}
	t, _, ok := g.tenantAccess(c, c.Param("id"), tenant.CapabilityTenantRead)
	if !ok {
		return
	}
	if c.GetString(authRoleKey) != roleAdmin {
		respondError(c, http.StatusForbidden, CodeForbidden, "only the platform operator may release infrastructure resources")
		return
	}
	binding, ok := g.findUsageBinding(c, t.ID, c.Param("bindingId"))
	if !ok {
		return
	}
	var err error
	if binding.ResourceKind == "Node" {
		err = g.tenancy.stores.ReleaseNode(c.Request.Context(), binding.ID, func(ctx context.Context) error { return g.checkNodeRelease(ctx, binding.ResourceName) })
	} else {
		err = g.tenancy.stores.DeleteUsageBinding(c.Request.Context(), binding.ID)
	}
	if errors.Is(err, errNodeInUse) {
		respondErrorWithDetails(c, http.StatusConflict, CodeConflict, localizedMessage(requestLanguage(c),
			"节点仍被任务占用或预留。请先停止相关任务，等节点空闲后再回收。",
			"The node is in use or reserved by a task. Stop the relevant tasks and retry once the node is free."),
			map[string]any{"reason": "node_in_use", "node": binding.ResourceName})
		return
	}
	if err != nil {
		respondTenantStoreError(c, "failed to delete usage binding", err)
		return
	}
	g.tenancy.bindings.Invalidate(t.ID)
	c.Status(http.StatusNoContent)
}

// findUsageBinding loads one binding of a tenant, so that a binding of another
// tenant cannot be released through this tenant's route.
func (g *Gateway) findUsageBinding(c *gin.Context, tenantID, bindingID string) (*tenant.UsageBinding, bool) {
	bindings, err := g.tenancy.stores.ListUsageBindings(c.Request.Context(), tenant.ListUsageBindingsOptions{TenantID: tenantID})
	if err != nil {
		respondTenantStoreError(c, "failed to read usage bindings", err)
		return nil, false
	}
	for i := range bindings {
		if bindings[i].ID == bindingID {
			return &bindings[i], true
		}
	}
	respondError(c, http.StatusNotFound, CodeResourceNotFound, "usage binding not found")
	return nil, false
}

var errNodeInUse = errors.New("node is in use")

// checkNodeRelease treats native placement compiled for a pending Task as a
// reservation even before its Pod or observed-node status appears.
func (g *Gateway) checkNodeRelease(ctx context.Context, node string) error {
	if g.kubeClient == nil {
		return fmt.Errorf("node observations unavailable")
	}
	client := g.kubeClient.RlinfV1alpha1()
	pods, err := client.Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list workers: %w", err)
	}
	for _, pod := range pods.Items {
		if pod.Status.Node == node && pod.Status.Phase != api.PodPhaseSucceeded && pod.Status.Phase != api.PodPhaseFailed {
			return errNodeInUse
		}
	}
	tasks, err := client.Tasks(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list tasks: %w", err)
	}
	for i := range tasks.Items {
		task := &tasks.Items[i]
		switch task.Status.Phase {
		case api.TaskPhaseStopped, api.TaskPhaseSucceeded, api.TaskPhaseFailed:
			continue
		}
		if slices.Contains(task.Status.ObservedNodes, node) {
			return errNodeInUse
		}
		if task.Spec.Suspended || task.Spec.Workload.Template == nil {
			continue
		}
		spec := &task.Spec.Workload.Template.Spec
		if spec.NodeName == node {
			return errNodeInUse
		}
		if spec.Affinity == nil || spec.Affinity.NodeAffinity == nil || spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
			continue
		}
		for _, term := range spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms {
			for _, field := range term.MatchFields {
				if field.Key == "metadata.name" && field.Operator == corev1.NodeSelectorOpIn && slices.Contains(field.Values, node) {
					return errNodeInUse
				}
			}
		}
	}
	return nil
}
