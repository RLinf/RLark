package server

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (s *Server) universalPodScope(c *gin.Context) (api.UniversalPodNodeReference, bool) {
	node, _, ok := s.currentNodeSession(c)
	if !ok {
		return api.UniversalPodNodeReference{}, false
	}
	i, ok := s.nodeServiceIdentity(c)
	if !ok {
		return api.UniversalPodNodeReference{}, false
	}
	if i.Runtime != api.AgentTypeDocker {
		c.JSON(http.StatusForbidden, gin.H{"error": "ExecutionRuntimeDenied"})
		return api.UniversalPodNodeReference{}, false
	}
	service := node.Status.AgentService
	if service == nil || !service.ExecutionSupported || service.ExecutionReason != "UniversalPodDockerPreview" || service.SessionID != node.Status.NodeServiceSessionID || service.ReceivedAt.After(s.nodeServiceTime()) || s.nodeServiceTime().Sub(service.ReceivedAt.Time) >= 60*time.Second {
		c.JSON(http.StatusForbidden, gin.H{"error": "ExecutionNotEnabled"})
		return api.UniversalPodNodeReference{}, false
	}
	// currentNodeSession proves the unique Cluster owner and current Node UID.
	return api.UniversalPodNodeReference{TenantID: i.TenantID, ClusterID: i.ClusterID, ClusterUID: string(node.OwnerReferences[0].UID), NodeID: i.NodeID, NodeUID: string(node.UID)}, true
}

func universalPodAuthorized(p *api.UniversalPod, scope api.UniversalPodNodeReference) error {
	if err := universalpod.Validate(p); err != nil {
		return err
	}
	if p.UID == "" || p.Spec.Node != scope || tenant.IDOf(p) != scope.TenantID || p.Spec.Runtime.Kind != api.RuntimeKind("Docker") || p.Spec.Runtime.Workload != "rlinf.io/universal-pod" || p.Spec.Runtime.Version != "v1" {
		return fmt.Errorf("execution scope mismatch")
	}
	return nil
}

func (s *Server) handleUniversalPodTargets(c *gin.Context) {
	scope, ok := s.universalPodScope(c)
	if !ok {
		return
	}
	store, err := universalpod.NewStore(s.rlarkClient)
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	pods, err := store.List(c.Request.Context(), apis.RLarkAgentNamespacePrefix+scope.ClusterID)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "ExecutionInventoryUnavailable"})
		return
	}
	result := apis.UniversalPodTargets{Node: scope, Items: []api.UniversalPod{}}
	referencesOnly := c.Query("view") == "references"
	for i := range pods {
		if universalPodAuthorized(&pods[i], scope) == nil {
			if referencesOnly {
				result.Items = append(result.Items, api.UniversalPod{ObjectMeta: metav1.ObjectMeta{Name: pods[i].Name, UID: pods[i].UID}})
				continue
			}
			result.Items = append(result.Items, *pods[i].DeepCopy())
		}
	}
	c.JSON(http.StatusOK, result)
}

func (s *Server) authorizedUniversalPod(c *gin.Context) (*api.UniversalPod, bool) {
	scope, ok := s.universalPodScope(c)
	if !ok {
		return nil, false
	}
	p, err := s.rlarkClient.RlinfV1alpha1().UniversalPods(apis.RLarkAgentNamespacePrefix+scope.ClusterID).Get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			c.JSON(http.StatusNotFound, gin.H{"error": "ExecutionTargetNotFound"})
			return nil, false
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "ExecutionTargetUnavailable"})
		return nil, false
	}
	if universalPodAuthorized(p, scope) != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "ExecutionTargetDenied"})
		return nil, false
	}
	return p, true
}

func (s *Server) handleUniversalPodTarget(c *gin.Context) {
	p, ok := s.authorizedUniversalPod(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, p)
}

func (s *Server) handleUniversalPodObservation(c *gin.Context) {
	p, ok := s.authorizedUniversalPod(c)
	if !ok {
		return
	}
	var o api.UniversalPodObservation
	if err := decodeNodeServiceBody(c, &o); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidExecutionObservation"})
		return
	}
	// Server time, not client time, determines observation freshness.
	o.ReceivedAt = metav1.NewTime(s.nodeServiceTime())
	for _, member := range o.Members {
		if len(member.ID) > 256 || len(member.Name) > 253 || len(member.Message) > 4096 || len(member.Reason) > 128 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidExecutionObservation"})
			return
		}
	}
	if len(o.Members) > 1000 || len(o.Message) > 4096 || len(o.Reason) > 128 || universalpod.ValidateObservation(p, o) != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "ExecutionObservationConflict"})
		return
	}
	p.Status.Observation = &o
	store, err := universalpod.NewStore(s.rlarkClient)
	if err == nil {
		_, err = store.UpdateStatus(c.Request.Context(), p)
	}
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "ExecutionObservationConflict"})
		return
	}
	c.Status(http.StatusNoContent)
}
