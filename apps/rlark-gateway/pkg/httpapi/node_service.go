package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (g *Gateway) allowNodeWorkloadOperation(c *gin.Context) bool {
	if g.kubeClient == nil {
		return true
	} // Existing handler reports missing dependencies.
	namespace, name := c.Query("namespace"), c.Param("name")
	if namespace == "" || name == "" {
		return true
	}
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return false
	}
	node, err := g.kubeClient.RlinfV1alpha1().Nodes(namespace).Get(c.Request.Context(), name, metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, "get Node", err)
		return false
	}
	if node.Spec.Runtime.Type == v1alpha1.AgentTypeDocker || node.Spec.Runtime.Type == v1alpha1.AgentTypeRaw {
		respondError(c, http.StatusConflict, CodeResourceConflict, "service-only node does not support workload lifecycle operations")
		return false
	}
	return true
}
