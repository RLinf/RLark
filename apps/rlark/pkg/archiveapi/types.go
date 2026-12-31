// Package archiveapi defines versioned snapshot and restore service contracts.
package archiveapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/resourcequery"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"k8s.io/apimachinery/pkg/util/validation"
)

var (
	ErrInvalid   = errors.New("invalid archive request")
	ErrNotFound  = errors.New("archive record not found")
	ErrConflict  = errors.New("archive identity conflict")
	ErrForbidden = errors.New("archive scope denied")
)

// Scope is delegated only by verified privileged callers, never HTTP headers
// supplied by an end user. Empty scopes deny access.
type Scope struct {
	SharedNodes []string `json:"sharedNodes,omitempty"`
	All         bool     `json:"all,omitempty"`
	Tenants     []string `json:"tenants,omitempty"`
}

func (s Scope) Allows(id string) bool {
	if s.All {
		return true
	}
	if id == "" {
		id = tenant.DefaultID
	}
	for _, t := range s.Tenants {
		if t == id {
			return true
		}
	}
	return false
}
func (s Scope) Validate() error {
	if !s.All && len(s.Tenants) == 0 {
		return ErrForbidden
	}
	for _, t := range s.Tenants {
		if strings.TrimSpace(t) == "" || strings.Contains(t, ",") {
			return ErrInvalid
		}
	}
	return nil
}

// Ref identifies a resource instance, not a name-only latest lookup.
type Ref struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	UID       string `json:"uid,omitempty"`
}

// Snapshot is an observation, not the management API's current state. Revision
// is a content hash; instance history contains a last saved state, not events.
type Snapshot struct {
	Ref      Ref                  `json:"ref"`
	Tenant   string               `json:"tenant"`
	Revision string               `json:"revision"`
	Object   json.RawMessage      `json:"object"`
	Resource *ResourceObservation `json:"resource,omitempty"`
}

// ResourceObservation is the bounded resource view. Object is the diagnostic
// saved Kubernetes payload, not a stable business object or active state.
type ResourceObservation struct {
	Labels            map[string]string `json:"labels,omitempty"`
	ResourceCreatedAt *time.Time        `json:"resourceCreatedAt,omitempty"`
	Phase             string            `json:"phase,omitempty"`
	Domain            string            `json:"domain,omitempty"`
}
type Query struct {
	Scope   Scope                     `json:"scope"`
	Kind    string                    `json:"kind"`
	View    string                    `json:"view"` // latest or instances
	Options resourcequery.ListOptions `json:"filters"`
}
type Page struct {
	Items   []Snapshot `json:"items"`
	Total   int        `json:"total"`
	Limit   int        `json:"limit"`
	Offset  int        `json:"offset"`
	HasMore bool       `json:"hasMore"`
}
type Lookup struct {
	Scope Scope `json:"scope"`
	Ref   Ref   `json:"ref"`
}
type Tag struct {
	Key    string   `json:"key"`
	Values []string `json:"values"`
}
type Reader interface {
	List(context.Context, Query) (*Page, error)
	Get(context.Context, Lookup) (*Snapshot, error)
}

type JobTagReader interface {
	Tags(context.Context, Query) ([]Tag, error)
}

func ValidateRef(r Ref, instance bool) error {
	switch r.Kind {
	case "jobs", "workflows":
		if r.Namespace != "" {
			return ErrInvalid
		}
	case "tasks", "nodes":
		if instance && r.Namespace == "" {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	if r.Name == "" || (instance && r.UID == "") {
		return ErrInvalid
	}
	return nil
}
func ValidateQuery(q Query) error {
	if err := q.Scope.Validate(); err != nil {
		return err
	}
	if q.View != "latest" && q.View != "instances" {
		return ErrInvalid
	}
	if err := ValidateRef(Ref{Kind: q.Kind, Name: "query"}, false); err != nil {
		return err
	}
	if (q.Kind == "jobs" || q.Kind == "workflows") && q.Options.Namespace != "" {
		return ErrInvalid
	}
	if q.Options.Limit < 1 || q.Options.Limit > 500 || q.Options.Offset < 0 {
		return ErrInvalid
	}
	for _, f := range q.Options.FieldSelector {
		switch f.Path {
		case "status.phase", "metadata.name", "metadata.uid", "spec.domain":
		default:
			return fmt.Errorf("unsupported field %q: %w", f.Path, ErrInvalid)
		}
		if f.Path == "spec.domain" && q.Kind != "jobs" && q.Kind != "nodes" {
			return ErrInvalid
		}
		if f.Op != "=" && f.Op != "!=" {
			return ErrInvalid
		}
	}
	for _, f := range q.Options.LabelSelector {
		if len(validation.IsQualifiedName(f.Key)) > 0 || (f.Op != "=" && f.Op != "!=" && f.Op != "in") {
			return ErrInvalid
		}
	}
	for _, o := range q.Options.OrderBy {
		parts := strings.Fields(o)
		if len(parts) < 1 || len(parts) > 2 {
			return ErrInvalid
		}
		switch parts[0] {
		case "name", "namespace", "created_at", "resourceCreatedAt", "uid", "status.phase":
		default:
			return ErrInvalid
		}
		if len(parts) == 2 && parts[1] != "asc" && parts[1] != "desc" {
			return ErrInvalid
		}
	}
	if q.Kind != "jobs" && len(q.Options.TagSelector) > 0 {
		return ErrInvalid
	}
	for _, f := range q.Options.TagSelector {
		if f.Key == "" || f.Value == "" {
			return ErrInvalid
		}
	}
	return nil
}

// DeleteJobRequest binds an explicit deletion to the latest snapshot approved by Gateway.
type DeleteJobRequest struct {
	Scope          Scope  `json:"scope"`
	SourceUID      string `json:"sourceUID"`
	SourceRevision string `json:"sourceRevision"`
}

// RestoreRequest binds a privileged caller's admission decision to the exact
// version it read from the latest Job snapshot.
type RestoreRequest struct {
	Scope          Scope  `json:"scope"`
	SourceUID      string `json:"sourceUID"`
	SourceRevision string `json:"sourceRevision"`
	// ReplacementSpec is the complete spec admitted for an archived Job PUT.
	// Other restore callers use the saved spec. Both paths create suspended.
	ReplacementSpec *api.JobSpec `json:"replacementSpec,omitempty"`
}
