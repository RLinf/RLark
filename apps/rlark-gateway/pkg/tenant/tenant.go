// Package tenant defines the tenant domain model owned by the user-platform
// extension: the tenant record, lifecycle status, settings whitelist, role to
// capability mapping, store contracts, and identifier formats.
//
// The core RLark contract this extension satisfies is the identity and
// namespace-resolution view in github.com/rlinf/rlark/apps/rlark/pkg/tenant.
// This package must not be imported by the core; the dependency direction is
// extension -> core.
package tenant

import (
	"fmt"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"regexp"
	"time"
	"unicode/utf8"

	coretenant "github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

const (
	// DefaultID is assigned logically to tenants created before tenancy.
	DefaultID = coretenant.DefaultID
	// DefaultNamespace is the data-plane workload namespace of the default tenant.
	DefaultNamespace = coretenant.DefaultNamespace
)

// Tenant is the business tenant record. ID is the only identifier;
// DisplayName is user-provided display text with no uniqueness constraint.
type Tenant struct {
	OwnerUsername string             `json:"ownerUsername,omitempty"`
	Conditions    []metav1.Condition `json:"conditions,omitempty"`
	ID            string             `json:"id"`
	DisplayName   string             `json:"displayName"`
	Description   string             `json:"description,omitempty"`
	Status        Status             `json:"status,omitempty"`
	StatusReason  string             `json:"statusReason,omitempty"`
	Settings      Settings           `json:"settings,omitempty"`
	CreatedBy     string             `json:"createdBy,omitempty"`
	// ParentID is reserved for a later organization-hierarchy phase.
	ParentID          string            `json:"parentId,omitempty"`
	CreatedAt         time.Time         `json:"createdAt,omitzero"`
	UpdatedAt         time.Time         `json:"updatedAt,omitzero"`
	Revision          int64             `json:"revision,omitempty"`
	DefaultNamespace  string            `json:"namespace"`
	ClusterNamespaces map[string]string `json:"clusterNamespaces,omitempty"`
}

var displayNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,30}$`)

// ValidateDisplayName checks the required display name: it must start with a
// letter, contain only letters, digits, and underscores, and be at most 31
// characters long. The store enforces case-insensitive uniqueness.
func ValidateDisplayName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: displayName is required", ErrInvalidArgument)
	}
	if !displayNamePattern.MatchString(name) {
		return fmt.Errorf("%w: displayName %q must start with a letter, use only letters, digits, or underscores, and contain at most 31 characters", ErrInvalidArgument, name)
	}
	return nil
}

// ValidateDescription checks the optional tenant description on write.
func ValidateDescription(description string) error {
	if utf8.RuneCountInString(description) > 200 {
		return fmt.Errorf("%w: description must be at most 200 characters", ErrInvalidArgument)
	}
	return nil
}

// CoreView projects the business record onto the core identity view consumed
// by the control plane and the data-plane agents.
func (t Tenant) CoreView() coretenant.Tenant {
	return coretenant.Tenant{
		ID:                t.ID,
		Name:              t.DisplayName,
		DefaultNamespace:  t.DefaultNamespace,
		ClusterNamespaces: t.ClusterNamespaces,
	}
}

// Compile-time assertion that the store-backed provider satisfies the core
// provider contract consumed by the control plane and the data-plane agents.
var _ coretenant.Provider = StoreProvider{}
