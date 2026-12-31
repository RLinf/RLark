// Package tenant defines tenant identity and data-plane namespace resolution.
//
// This package is the core contract shared by the control plane and the
// data-plane agents: stable tenant identity, the tenant label and creator
// annotations carried by core resources, and namespace resolution. Business
// tenant administration -- lifecycle, members, roles, settings, and billing
// style records -- belongs to the user-platform extension that owns its own
// store, not to the core.
package tenant

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// DefaultID is assigned logically to resources created before tenant metadata existed.
	DefaultID = "default"
	// DefaultNamespace is the data-plane workload namespace for the default tenant.
	DefaultNamespace = "ns-default"

	IDLabel             = "rlark.io/tenant-id"
	CreatedByAnnotation = "rlark.io/created-by"
	// CreatedByUsernameAnnotation records a readable display name of the
	// object's creator when the write path supplies one. It is a display
	// snapshot only: authorization reads the identity recorded in
	// CreatedByAnnotation, and this annotation is not rewritten when an
	// account is renamed. An empty value writes nothing.
	CreatedByUsernameAnnotation = "rlark.io/created-by-username"
)

// ErrNotFound reports that a provider has no tenant with the requested
// identifier. A Provider implementation must return an error that satisfies
// errors.Is(err, ErrNotFound) for a missing tenant and must not report a store
// failure as not-found.
var ErrNotFound = errors.New("tenant not found")

// Tenant describes the tenant identity carried by core resources and its
// data-plane namespace placement. It is a read-only core view: tenant
// administration state is owned by the user-platform extension.
type Tenant struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	DefaultNamespace  string            `json:"namespace"`
	ClusterNamespaces map[string]string `json:"clusterNamespaces,omitempty"`
}

// WorkloadGate reports whether a tenant's current state forbids starting new
// workloads. It is a deliberately narrow, read-only contract: the core asks one
// yes/no question and never learns the tenant's lifecycle model, its settings,
// or where those are stored.
//
// Tenant administration state -- status, suspend policy, members, roles -- is
// owned by the user-platform extension that has its own store. The core cannot
// read that store, so an implementation is injected by whoever owns it. A nil
// gate means gating is not configured, which keeps deployments that have no
// tenant administration running unchanged.
type WorkloadGate interface {
	// StopNewWorkloads reports whether resources owned by tenantID must not
	// start new workloads right now. An error means the answer is unknown; the
	// caller keeps working rather than freezing every tenant on a store outage.
	StopNewWorkloads(ctx context.Context, tenantID string) (bool, error)
}

var businessTenantID = regexp.MustCompile(`^te-[a-f0-9]{16}$`)

// ValidID reports whether id is a canonical default or business tenant identity.
func ValidID(id string) bool { return id == DefaultID || businessTenantID.MatchString(id) }

// WorkloadNamespace maps a trusted tenant identity to its Kubernetes data-plane
// namespace. Callers reading historical objects normalize missing identity at
// their trusted boundary. An invalid explicit ID must never select a namespace.
func WorkloadNamespace(tenantID string) (string, error) {
	if tenantID == DefaultID {
		return DefaultNamespace, nil
	}
	if !businessTenantID.MatchString(tenantID) {
		return "", fmt.Errorf("invalid business tenant ID %q", tenantID)
	}
	return "ns-" + tenantID, nil
}

// Provider supplies tenants and resolves their data-plane namespaces.
//
// Error contract: Get and ResolveNamespace report an unknown tenant with an
// error satisfying errors.Is(err, ErrNotFound). Any other error means the
// provider could not answer, which a caller must not treat as "no such
// tenant". An empty identifier resolves to DefaultID in every implementation.
type Provider interface {
	List(context.Context) ([]Tenant, error)
	Get(context.Context, string) (*Tenant, error)
	ResolveNamespace(context.Context, string, string) (string, error)
}

// StaticProvider exposes the backwards-compatible default tenant. It can be
// replaced by a persistent provider without changing callers.
type StaticProvider struct{}

func (StaticProvider) List(context.Context) ([]Tenant, error) {
	return []Tenant{DefaultTenant()}, nil
}

func (StaticProvider) Get(_ context.Context, id string) (*Tenant, error) {
	if id == "" {
		id = DefaultID
	}
	if id != DefaultID {
		return nil, fmt.Errorf("%w: tenant %q does not exist", ErrNotFound, id)
	}
	t := DefaultTenant()
	return &t, nil
}

func (p StaticProvider) ResolveNamespace(ctx context.Context, tenantID, clusterID string) (string, error) {
	t, err := p.Get(ctx, tenantID)
	if err != nil {
		return "", err
	}
	return ResolveNamespaceFor(*t, clusterID)
}

// ResolveNamespaceFor resolves the data-plane namespace of a tenant view for a
// cluster. The order is fixed and shared by every Provider implementation: the
// per-cluster override, then the configured tenant default, then the workload
// namespace derived from the trusted tenant ID.
func ResolveNamespaceFor(t Tenant, clusterID string) (string, error) {
	if namespace := t.ClusterNamespaces[clusterID]; namespace != "" {
		return namespace, nil
	}
	if t.DefaultNamespace != "" {
		return t.DefaultNamespace, nil
	}
	return WorkloadNamespace(t.ID)
}

// IDOf returns the explicit tenant label or the backwards-compatible default.
func IDOf(object metav1.Object) string {
	if object != nil && object.GetLabels()[IDLabel] != "" {
		return object.GetLabels()[IDLabel]
	}
	return DefaultID
}

// SetIdentity writes normalized tenant and creator metadata to an object.
// createdBy is the creator identifier supplied by the write path and is
// recorded verbatim in CreatedByAnnotation; createdByUsername is an optional
// readable display snapshot written alongside it. Resolving the authenticated
// caller into a stable user identifier belongs to the layer that owns the
// request, because this package sees only what the caller passes in. An empty
// argument writes nothing for that field.
func SetIdentity(object metav1.Object, tenantID, createdBy, createdByUsername string) {
	if tenantID == "" {
		tenantID = DefaultID
	}
	labels := cloneMap(object.GetLabels())
	labels[IDLabel] = tenantID
	object.SetLabels(labels)
	username := strings.TrimSpace(createdByUsername)
	createdBy = strings.TrimSpace(createdBy)
	if createdBy == "" && username == "" {
		return
	}
	annotations := cloneMap(object.GetAnnotations())
	if createdBy != "" {
		annotations[CreatedByAnnotation] = createdBy
	}
	if username != "" {
		annotations[CreatedByUsernameAnnotation] = username
	}
	object.SetAnnotations(annotations)
}

// Inherit copies tenant identity and original creator metadata to a child.
func Inherit(parent, child metav1.Object) {
	createdBy, username := "", ""
	if parent != nil {
		annotations := parent.GetAnnotations()
		createdBy = annotations[CreatedByAnnotation]
		username = annotations[CreatedByUsernameAnnotation]
	}
	// Empty parent provenance must also clear any creator supplied by the child.
	annotations := cloneMap(child.GetAnnotations())
	delete(annotations, CreatedByAnnotation)
	delete(annotations, CreatedByUsernameAnnotation)
	child.SetAnnotations(annotations)
	SetIdentity(child, IDOf(parent), createdBy, username)
}

// DefaultTenant returns the single built-in tenant view. Every provider serves
// this view for DefaultID, so its definition lives here rather than being
// restated by each implementation.
func DefaultTenant() Tenant {
	return Tenant{ID: DefaultID, Name: "Default", DefaultNamespace: DefaultNamespace, ClusterNamespaces: map[string]string{}}
}

func cloneMap(source map[string]string) map[string]string {
	result := make(map[string]string, len(source)+1)
	for key, value := range source {
		result[key] = value
	}
	return result
}
