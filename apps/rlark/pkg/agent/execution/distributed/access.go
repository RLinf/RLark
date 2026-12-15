package distributed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
)

// Scope is assigned by trusted control-plane assembly, independently of Task
// namespace placement. ClusterUID fences deletion and recreation of a Cluster.
type Scope struct {
	TenantID   string `json:"tenantID"`
	ClusterID  string `json:"clusterID"`
	ClusterUID string `json:"clusterUID"`
}

func (s Scope) Validate() error {
	if s.TenantID == "" || s.ClusterID == "" || s.ClusterUID == "" {
		return fmt.Errorf("execution scope requires tenant, Cluster ID and Cluster UID")
	}
	return nil
}

// NodeIdentity identifies a business node and its current management object.
// Session changes do not change this identity or authorize moving assignments.
type NodeIdentity struct {
	Scope   Scope  `json:"scope"`
	NodeID  string `json:"nodeID"`
	NodeUID string `json:"nodeUID"`
}

func (n NodeIdentity) Validate() error {
	if err := n.Scope.Validate(); err != nil {
		return err
	}
	if n.NodeID == "" || n.NodeUID == "" {
		return fmt.Errorf("execution node requires business ID and object UID")
	}
	return nil
}

// AssignmentKey isolates equal candidate names across tenants, Cluster object
// incarnations and Runtime registrations. JSON tuple encoding avoids delimiters
// in business IDs becoming ambiguous. Node identity is deliberately not in the
// key: a changed node is a placement conflict, not a second assignment.
func AssignmentKey(scope Scope, id runtime.ID, kind runtime.ObjectKind, namespace, name string) string {
	data, _ := json.Marshal([]string{scope.TenantID, scope.ClusterID, scope.ClusterUID, string(id), kind.Group, kind.Version, kind.Kind, namespace, name})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

// ObservationPublication cannot change target intent. ExpectedVersion is the
// store CAS token read before effects, distinct from the desired-state Version.
type ObservationPublication struct {
	Key             string
	ExpectedVersion string
	AssignmentUID   string
	Version         int64
	Observation     Observation
}

// NodeAccess is the node-facing control boundary. Implementations bind an
// authenticated session and enforce scope on every method. No target mutation
// or whole-store CRUD is available here.
type NodeAccess interface {
	List(context.Context) ([]Assignment, error)
	Get(context.Context, string) (Assignment, error)
	Publish(context.Context, ObservationPublication) error
}
