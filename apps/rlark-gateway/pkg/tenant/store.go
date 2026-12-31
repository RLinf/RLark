package tenant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Sentinel errors returned by Store implementations. They support errors.Is
// so callers can map domain failures to transport-level responses without
// string matching.
var (
	// ErrNotFound reports that the requested tenant, membership, user, or
	// preference row does not exist.
	ErrNotFound = errors.New("tenant: not found")
	// ErrConflict reports an optimistic-concurrency or uniqueness conflict,
	// such as a revision mismatch or a duplicate exclusive binding.
	ErrConflict          = errors.New("tenant: conflict")
	ErrTenantNameTaken   = fmt.Errorf("%w: tenant name is already in use", ErrConflict)
	ErrUsernameTaken     = fmt.Errorf("%w: username is already in use", ErrConflict)
	ErrAmbiguousUsername = fmt.Errorf("%w: username identifies multiple accounts", ErrConflict)
	// ErrLastOwner reports an attempt to remove or demote the last active
	// TenantOwner of a tenant.
	ErrLastOwner = errors.New("tenant: last owner")
	// ErrLastAdministrator and ErrAdministratorRequired apply to the MVP role operation.
	ErrLastAdministrator     = errors.New("tenant: last active administrator")
	ErrAdministratorRequired = errors.New("tenant: active tenant administrator required")
	// ErrInvalidTransition reports an illegal tenant status transition.
	ErrInvalidTransition = errors.New("tenant: invalid status transition")
	// ErrInvalidArgument reports input rejected by domain validation.
	ErrInvalidArgument = errors.New("tenant: invalid argument")
	// ErrAdminLimit reports an attempt to grant an administrative role beyond
	// MaxTenantAdmins.
	ErrAdminLimit = errors.New("tenant: administrative role limit reached")
	// ErrProtectedSubject reports an attempt to manage a membership whose
	// subject is outside the tenant's authority, such as a platform
	// administrator.
	ErrProtectedSubject = errors.New("tenant: subject is not manageable by the tenant")
)

// SubjectType classifies the subject of a membership.
type SubjectType string

const (
	// SubjectTypeUser is the only subject type in the MVP.
	SubjectTypeUser SubjectType = "User"
	// SubjectTypeServiceAccount is reserved for a later phase.
	SubjectTypeServiceAccount SubjectType = "ServiceAccount"
)

// MembershipStatus is the membership lifecycle state. In the MVP it is always
// Active; removing a member deletes the row.
type MembershipStatus string

const (
	MembershipStatusActive MembershipStatus = "Active"
	// MembershipStatusInvited and MembershipStatusSuspended are reserved for
	// later phases (invitation flow, member suspension).
	MembershipStatusInvited   MembershipStatus = "Invited"
	MembershipStatusSuspended MembershipStatus = "Suspended"
)

// Membership binds a subject to a tenant with a set of built-in roles.
type Membership struct {
	RoleEligible *bool            `json:"roleEligible,omitempty"` // MVP member-list projection of active directory accounts
	Username     string           `json:"username,omitempty"`     // Local login and display name within TenantID.
	ID           string           `json:"id"`
	TenantID     string           `json:"tenantId"`
	SubjectID    string           `json:"subjectId"`
	SubjectType  SubjectType      `json:"subjectType"`
	Roles        []string         `json:"roles"`
	Status       MembershipStatus `json:"status"`
	JoinedAt     *time.Time       `json:"joinedAt,omitempty"`
	ExpiresAt    *time.Time       `json:"expiresAt,omitempty"` // later phase (expiring members)
	CreatedAt    time.Time        `json:"createdAt"`
	UpdatedAt    time.Time        `json:"updatedAt"`
	Revision     int64            `json:"revision"`
}

// UserStatus is the user directory state.
type UserStatus string

const (
	UserStatusActive   UserStatus = "Active"
	UserStatusDisabled UserStatus = "Disabled"
)

// PlatformRoleAdmin is the PlatformRole value that marks a platform operator.
// It is deliberately distinct from RolePlatformAdmin, which is the tenant-side
// role name used for authorization decisions inside Allows.
const PlatformRoleAdmin = "admin"

// User is a directory entry carrying the stable Subject ID. It never stores
// credentials; authentication is provided separately.
type User struct {
	LoginTenantID     string     `json:"-"`
	UsernameChangedAt *time.Time `json:"usernameChangedAt,omitempty"`
	ID                string     `json:"id"`
	Username          string     `json:"username"` // Globally unique directory name.
	DisplayName       string     `json:"displayName,omitempty"`
	PlatformRole      string     `json:"platformRole"` // "admin" / "user", orthogonal to tenant roles
	Status            UserStatus `json:"status"`
	CreatedAt         time.Time  `json:"createdAt"`
	UpdatedAt         time.Time  `json:"updatedAt"`
}

// Preferences records a subject's tenant selection preferences. Writing
// LastTenantID is best-effort and must never fail a request.
type Preferences struct {
	SubjectID       string    `json:"subjectId"`
	DefaultTenantID string    `json:"defaultTenantId,omitempty"`
	LastTenantID    string    `json:"lastTenantId,omitempty"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// BindingType distinguishes exclusive allocation from shared authorization of
// an infrastructure resource.
type BindingType string

const (
	// BindingTypeExclusive is whole-resource allocation; at most one tenant
	// holds an exclusive binding on a resource at a time (currently Nodes).
	BindingTypeExclusive BindingType = "exclusive"
	// BindingTypeShared is a shared usage authorization.
	BindingTypeShared BindingType = "shared"
)

// Operations permitted by a usage binding.
const (
	BindingOperationUse      = "use"
	BindingOperationSchedule = "schedule"
)

// UsageBinding grants a tenant usage of an infrastructure resource (Domain,
// Node, or Device), separate from owner-tenant labeling.
type UsageBinding struct {
	ID                string      `json:"id"`
	ResourceKind      string      `json:"resourceKind"` // Domain / Node / Device
	ResourceName      string      `json:"resourceName"`
	TenantID          string      `json:"tenantId"`
	BindingType       BindingType `json:"bindingType"`
	AllowedOperations []string    `json:"allowedOperations"`
	ExpiresAt         *time.Time  `json:"expiresAt,omitempty"` // never set on exclusive bindings
	CreatedBy         string      `json:"createdBy,omitempty"`
	CreatedAt         time.Time   `json:"createdAt"`
}

// ListTenantsOptions filters tenant listings.
type ListTenantsOptions struct {
	// Query is a case-insensitive substring match on DisplayName.
	Query string
	// Statuses restricts results to the given statuses; empty means all.
	Statuses []Status
}

// ListMembershipsOptions filters membership listings. At least one of the
// fields must be set.
type ListMembershipsOptions struct {
	IncludeRoleEligibility bool
	TenantID               string
	SubjectID              string
	// Search is a case-insensitive substring match on the tenant's member username
	// and display name.
	Search string
	// Role restricts results to memberships holding the given role; empty
	// means all roles.
	Role string
}

// Storage entry points are split by responsibility into small interfaces;
// consumers inject only what they need. A single persistent store type may
// implement all of them. Implementations live in the sibling
// tenantstore package; this package must not import it.

// TenantStore is the read/write entry point for tenant entities.
type TenantStore interface {
	// CreateTenant persists a new tenant and its first Owner membership in
	// one transaction. The ID is generated server-side; on primary-key
	// conflict the implementation regenerates and retries a bounded number
	// of times.
	CreateTenant(ctx context.Context, t Tenant, owner string) (*Tenant, error)
	GetTenant(ctx context.Context, id string) (*Tenant, error)
	ListTenants(ctx context.Context, opt ListTenantsOptions) ([]Tenant, error)
	// UpdateTenant applies mutate inside a single read-modify-write
	// transaction. expect, when non-zero, is a revision precondition;
	// mismatch returns an error wrapping ErrConflict.
	UpdateTenant(ctx context.Context, id string, mutate func(*Tenant) error, expect int64) (*Tenant, error)
	// TransitionStatus moves the tenant to the target status only when its
	// current status is in from; it records the event in the same
	// transaction.
	TransitionStatus(ctx context.Context, id string, from []Status, to Status, reason, actor string) (*Tenant, error)
	// SuspendTenant records the requested workload policy, the transition from
	// Active to Suspended, and its audit event in a single transaction.
	SuspendTenant(ctx context.Context, id, policy, reason, actor string) (*Tenant, error)
}

// MembershipStore is the read/write entry point for membership relations.
type MembershipStore interface {
	ListMemberships(ctx context.Context, opt ListMembershipsOptions) ([]Membership, error)
	// CreateMembership is insert-only. An existing subject in the tenant returns ErrConflict.
	CreateMembership(ctx context.Context, m Membership, actor string) (*Membership, error)
	// UpdateMembership changes roles only if the authorized ID and revision still match.
	UpdateMembership(ctx context.Context, m Membership, actor string) (*Membership, error)
	DeleteMembershipAtRevision(ctx context.Context, tenantID, memberID string, revision int64, actor string) error
	// TransferOwner promotes one subject and demotes the other owners in one transaction.
	// The returned IDs identify former owners whose cached memberships must be refreshed.
	TransferOwner(ctx context.Context, tenantID, subjectID, actor string) (*Membership, []string, error)
}

// MVPAdministratorStore supports an atomic update to the two public MVP roles.
// Full-mode membership providers do not need to implement this extension.
type MVPAdministratorStore interface {
	// SetAdministrator changes a member's MVP administrative status. It revalidates the
	// actor and target under the tenant lock and returns every changed subject for invalidation.
	SetAdministrator(ctx context.Context, target Membership, administrator bool, actor string) (*Membership, []string, error)
}

// ListUsageBindingsOptions filters usage binding listings; empty fields match
// everything.
type ListUsageBindingsOptions struct {
	ResourceKind string
	ResourceName string
	TenantID     string
}

// UsageBindingStore is the read/write entry point for resource usage bindings.
type UsageBindingStore interface {
	// NodeSchedulingGrants returns only currently schedulable Node names for this tenant.
	// A successful empty result is a non-nil map and grants no access.
	NodeSchedulingGrants(ctx context.Context, tenantID string) (map[string]bool, error)
	// CreateUsageBinding grants a tenant usage of a resource. Violating the
	// at-most-one-exclusive-binding-per-resource invariant or duplicating a
	// (resource, tenant) binding returns an error wrapping ErrConflict.
	CreateUsageBinding(ctx context.Context, b UsageBinding) (*UsageBinding, error)
	// DeleteUsageBinding releases a binding; a missing binding returns an
	// error wrapping ErrNotFound.
	DeleteUsageBinding(ctx context.Context, id string) error
	// ReleaseNode holds the allocation lock across the occupancy check and deletion.
	// Concurrent dispatch is fenced only for dispatchers participating in the lock protocol.
	ReleaseNode(ctx context.Context, id string, check func(context.Context) error) error
	ListUsageBindings(ctx context.Context, opt ListUsageBindingsOptions) ([]UsageBinding, error)
}

// PreferenceStore is the read/write entry point for user tenant preferences.
type PreferenceStore interface {
	Preferences(ctx context.Context, subjectID string) (*Preferences, error)
	// SetLastTenant records the most recently used tenant. It is
	// best-effort: callers log failures and continue.
	SetLastTenant(ctx context.Context, subjectID, tenantID string) error
	// SetDefaultTenant records the subject's explicit default tenant.
	// Callers must validate membership before writing.
	SetDefaultTenant(ctx context.Context, subjectID, tenantID string) error
}

// Event is an append-only audit record of a tenant lifecycle or membership
// operation. Payload is the event-type-specific detail document.
type Event struct {
	ID         int64           `json:"id"`
	TenantID   string          `json:"tenantId"`
	Type       string          `json:"type"`
	Actor      string          `json:"actor,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	OccurredAt time.Time       `json:"occurredAt"`
}

// EventStore is the read entry point for tenant audit events.
type EventStore interface {
	// ListTenantEvents returns the most recent events of a tenant, newest
	// first, bounded by limit (implementations apply a sane default and cap).
	ListTenantEvents(ctx context.Context, tenantID string, limit int) ([]Event, error)
}

// Credential is the password material of a subject, stored separately from
// the user directory entry. PasswordHash is a bcrypt hash and must never be
// serialized into API responses.
type Credential struct {
	SubjectID          string
	PasswordHash       string
	MustChangePassword bool
	UpdatedAt          time.Time
}

// UserStore is the read entry point for the persistent user directory.
type UserStore interface {
	GetUserByID(ctx context.Context, id string) (*User, error)
	GetUserByUsername(ctx context.Context, username string) (*User, error)
	GetTenantLoginUser(ctx context.Context, username, qualifier string) (*User, string, error)
	ListUsers(ctx context.Context) ([]User, error)
	// ListTenantIDsBySubject returns the IDs of tenants the subject is an
	// active member of, ordered by membership creation time.
	ListTenantIDsBySubject(ctx context.Context, subjectID string) ([]string, error)
}

// CredentialStore is the read/write entry point for password credentials.
type CredentialStore interface {
	// GetCredential returns the credential of a subject; a missing row
	// returns an error wrapping ErrNotFound.
	GetCredential(ctx context.Context, subjectID string) (*Credential, error)
	// SetCredential upserts the hash and must-change flag for an active account.
	// A missing or inactive subject returns ErrNotFound.
	SetCredential(ctx context.Context, subjectID, passwordHash string, mustChange bool) error
}

// OverviewStats is the server-side aggregate backing the tenant overview API.
type OverviewStats struct {
	MembersTotal  int            `json:"total"`
	MembersByRole map[string]int `json:"byRole"`
	Jobs          int            `json:"jobs"`
	Workflows     int            `json:"workflows"`
	RecentEvents  []Event        `json:"recentEvents"`
	ObservedAt    time.Time      `json:"observedAt"`
}

// OverviewStore is the read entry point for tenant overview aggregates.
type OverviewStore interface {
	TenantOverview(ctx context.Context, tenantID string) (*OverviewStats, error)
}
