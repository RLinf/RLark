package tenantstore

import (
	"encoding/json"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"time"

	"github.com/uptrace/bun"
)

// TenantModel is the persisted form of a business tenant. Revision implements
// optimistic locking: every Spec-level update increments it and compares the
// expected value in the WHERE clause. ParentID is reserved for a later
// organization-hierarchy phase and is never written in the MVP.
type TenantModel struct {
	OwnerUsername    string             `bun:"owner_username,scanonly"`
	DomainConditions []metav1.Condition `bun:"domain_conditions,type:jsonb,notnull,default:'[]'"`
	bun.BaseModel    `bun:"table:tenants,alias:tn"`

	ID           string          `bun:"id,pk"`
	DisplayName  string          `bun:"display_name,notnull"`
	Description  string          `bun:"description"`
	Status       string          `bun:"status,notnull"`
	StatusReason string          `bun:"status_reason"`
	Settings     json.RawMessage `bun:"settings,type:jsonb,notnull,default:'{}'"`
	CreatedBy    string          `bun:"created_by,notnull"`
	ParentID     string          `bun:"parent_id"`
	CreatedAt    time.Time       `bun:"created_at,notnull"`
	UpdatedAt    time.Time       `bun:"updated_at,notnull"`
	SuspendedAt  *time.Time      `bun:"suspended_at,nullzero"`
	DeletingAt   *time.Time      `bun:"deleting_at,nullzero"`
	DeletedAt    *time.Time      `bun:"deleted_at,nullzero"`
	Revision     int64           `bun:"revision,notnull,default:1"`
}

// TenantMembershipModel binds a subject (user or service account) to a tenant
// with a set of roles. Membership status is always Active in the MVP; removing
// a member deletes the row physically, there is no Invited/Suspended flow and
// no invited_by/expires_at columns.
type TenantMembershipModel struct {
	RoleEligible  *bool  `bun:"role_eligible,scanonly"`
	Username      string `bun:"username,nullzero"`
	bun.BaseModel `bun:"table:tenant_memberships,alias:tm"`

	ID          string     `bun:"id,pk"`
	TenantID    string     `bun:"tenant_id,notnull"`
	SubjectID   string     `bun:"subject_id,notnull"`
	SubjectType string     `bun:"subject_type,notnull"`
	Roles       []string   `bun:"roles,array,notnull"`
	Status      string     `bun:"status,notnull"`
	JoinedAt    *time.Time `bun:"joined_at,nullzero"`
	CreatedAt   time.Time  `bun:"created_at,notnull"`
	UpdatedAt   time.Time  `bun:"updated_at,notnull"`
	Revision    int64      `bun:"revision,notnull,default:1"`
}

// UserModel is a platform user identity. It never stores password material;
// credentials live in user_credentials keyed by subject ID.
type UserModel struct {
	UsernameChangedAt *time.Time `bun:"username_changed_at"`
	bun.BaseModel     `bun:"table:users,alias:usr"`

	ID            string    `bun:"id,pk"`
	Username      string    `bun:"username,notnull"`
	LoginTenantID string    `bun:"login_tenant_id,nullzero"`
	DisplayName   string    `bun:"display_name"`
	PlatformRole  string    `bun:"platform_role,notnull"`
	Status        string    `bun:"status,notnull"`
	CreatedAt     time.Time `bun:"created_at,notnull"`
	UpdatedAt     time.Time `bun:"updated_at,notnull"`
}

// UserCredentialModel stores the password hash for a subject, separated from
// the user row so that listing users never selects credential material.
type UserCredentialModel struct {
	bun.BaseModel `bun:"table:user_credentials,alias:uc"`

	SubjectID          string    `bun:"subject_id,pk"`
	PasswordHash       string    `bun:"password_hash,notnull"`
	MustChangePassword bool      `bun:"must_change_password,notnull,default:false"`
	UpdatedAt          time.Time `bun:"updated_at,notnull"`
}

// UserTenantPreferenceModel records a subject's default and last-used tenant.
type UserTenantPreferenceModel struct {
	bun.BaseModel `bun:"table:user_tenant_preferences,alias:utp"`

	SubjectID       string    `bun:"subject_id,pk"`
	DefaultTenantID string    `bun:"default_tenant_id"`
	LastTenantID    string    `bun:"last_tenant_id"`
	UpdatedAt       time.Time `bun:"updated_at,notnull"`
}

// TenantQuotaModel holds per-tenant resource limits. The table is created by
// the schema initializer but not enforced in the MVP; no code path writes it
// yet.
type TenantQuotaModel struct {
	bun.BaseModel `bun:"table:tenant_quotas,alias:tq"`

	TenantID   string    `bun:"tenant_id,pk"`
	Resource   string    `bun:"resource,pk"`
	LimitValue int64     `bun:"limit_value,notnull"`
	CreatedAt  time.Time `bun:"created_at,notnull"`
	UpdatedAt  time.Time `bun:"updated_at,notnull"`
}

// TenantEventModel is an append-only audit record of tenant lifecycle and
// membership operations. It is distinct from logs and resource events.
type TenantEventModel struct {
	bun.BaseModel `bun:"table:tenant_events,alias:tev"`

	ID         int64           `bun:"id,pk,autoincrement"`
	TenantID   string          `bun:"tenant_id,notnull"`
	Type       string          `bun:"type,notnull"`
	Actor      string          `bun:"actor"`
	Payload    json.RawMessage `bun:"payload,type:jsonb"`
	OccurredAt time.Time       `bun:"occurred_at,notnull"`
}

// ResourceUsageBindingModel grants a tenant the right to use a shared
// infrastructure resource. binding_type is "exclusive" or "shared"; a partial
// unique index guarantees at most one exclusive binding per resource.
// expires_at is never set on exclusive bindings.
type ResourceUsageBindingModel struct {
	bun.BaseModel `bun:"table:resource_usage_bindings,alias:rub"`

	ID                string     `bun:"id,pk"`
	ResourceKind      string     `bun:"resource_kind,notnull"`
	ResourceName      string     `bun:"resource_name,notnull"`
	TenantID          string     `bun:"tenant_id,notnull"`
	BindingType       string     `bun:"binding_type,notnull"`
	AllowedOperations []string   `bun:"allowed_operations,array,notnull"`
	ExpiresAt         *time.Time `bun:"expires_at,nullzero"`
	CreatedBy         string     `bun:"created_by"`
	CreatedAt         time.Time  `bun:"created_at,notnull"`
}
