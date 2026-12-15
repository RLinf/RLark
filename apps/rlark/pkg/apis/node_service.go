package apis

import (
	"fmt"
	"strings"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	NodeServiceRole   = "node-service"
	MetaNodeID        = "node-id"
	MetaNodeRuntime   = "node-runtime"
	MetaNodeTenantID  = "node-tenant-id"
	NodeSessionHeader = "X-RLark-Node-Session"
	NodeServicePath   = "/api/agent/node"
)

// NodeServiceIdentity comes exclusively from authenticated certificate metadata.
type NodeServiceIdentity struct {
	ClusterID string
	NodeID    string
	Runtime   v1alpha1.AgentType
	TenantID  string
}

func NodeIdentityFromMetadata(meta map[string]string) (NodeServiceIdentity, error) {
	i := NodeServiceIdentity{ClusterID: meta[MetaAgentID], NodeID: meta[MetaNodeID], Runtime: v1alpha1.AgentType(meta[MetaNodeRuntime]), TenantID: meta[MetaNodeTenantID]}
	if meta[MetaCertRole] != NodeServiceRole || len(validation.IsDNS1123Label(RLarkAgentNamespacePrefix+i.ClusterID)) != 0 || i.ClusterID == "" || strings.TrimSpace(i.NodeID) != i.NodeID || i.NodeID == "" || len(i.NodeID) > 253 || i.TenantID == "" || len(validation.IsValidLabelValue(i.TenantID)) != 0 {
		return NodeServiceIdentity{}, fmt.Errorf("invalid node-service identity")
	}
	if i.Runtime != v1alpha1.AgentTypeDocker && i.Runtime != v1alpha1.AgentTypeRaw {
		return NodeServiceIdentity{}, fmt.Errorf("unsupported node-service runtime")
	}
	return i, nil
}

type NodeSessionRequest struct {
	InstanceID string `json:"instanceID"`
}
type NodeDesired struct {
	Name            string            `json:"name"`
	UID             string            `json:"uid"`
	Generation      int64             `json:"generation"`
	NodeLabels      map[string]string `json:"nodeLabels"`
	NodeAnnotations map[string]string `json:"nodeAnnotations"`
	Unschedulable   bool              `json:"unschedulable"`
}
type NodeSessionResponse struct {
	Session string      `json:"session"`
	Desired NodeDesired `json:"desired"`
}
type NodeObservation struct {
	UID               string                          `json:"uid"`
	Generation        int64                           `json:"generation"`
	Sequence          int64                           `json:"sequence"`
	Service           v1alpha1.NodeAgentService       `json:"service"`
	Backend           v1alpha1.NodeBackendObservation `json:"backend"`
	Labels            map[string]string               `json:"labels"`
	LabelsStatus      *v1alpha1.NodeLabelsStatus      `json:"labelsStatus,omitempty"`
	Annotations       map[string]string               `json:"annotations"`
	AnnotationsStatus *v1alpha1.NodeAnnotationsStatus `json:"annotationsStatus,omitempty"`
}
