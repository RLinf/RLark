package security

import (
	"crypto/sha256"
	"fmt"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"time"
)

// AgentMaterialName separates the single current deployment bundle from
// unbound bootstrap material and from earlier instances of the same cluster.
func (q AccessQuery) AgentMaterialName() string {
	if q.ClusterUID == "" {
		return common.AgentCertSecretPrefix + q.ClusterID
	}
	return fmt.Sprintf("rlark-access-agent-%x", sha256.Sum256([]byte(q.ClusterUID)))
}

// AccessScope fences management operations, not the signed logical identity.
type AccessScope struct {
	ClusterUID string `json:"cluster_uid"`
	TenantID   string `json:"tenant_id"`
}

type AccessQuery struct {
	AccessScope
	ClusterID string `json:"cluster_id"`
}

type AccessPage struct {
	AccessQuery
	Continue string `json:"continue,omitempty"`
}

// AccessCredential contains public metadata only. Status is computed on read.
type AccessCredential struct {
	Legacy   bool `json:"legacy,omitempty"`
	Material bool `json:"material,omitempty"`
	AccessQuery
	ID           string    `json:"id"`
	Profile      string    `json:"profile"`
	NodeID       string    `json:"node_id,omitempty"`
	Runtime      string    `json:"runtime,omitempty"`
	Serial       string    `json:"serial_number"`
	SubjectKeyID string    `json:"subject_key_id"`
	IssuedAt     time.Time `json:"issued_at"`
	NotBefore    time.Time `json:"not_before"`
	ExpiresAt    time.Time `json:"expires_at"`
	Status       string    `json:"status"`
}
