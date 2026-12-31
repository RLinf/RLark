package tenant

// Capability names an operation class that a subject may perform within a
// tenant. Capability checks are centralized in Allows; handlers must not
// compare role strings directly.
type Capability string

// Capability enumeration. quota.write is never granted to tenant roles; only
// the platform admin may change quotas.
const (
	CapabilityTenantRead       Capability = "tenant.read"
	CapabilityTenantUpdate     Capability = "tenant.update"
	CapabilityTenantDelete     Capability = "tenant.delete"
	CapabilityTenantSuspend    Capability = "tenant.suspend"
	CapabilityMemberRead       Capability = "member.read"
	CapabilityMemberWrite      Capability = "member.write"
	CapabilityMemberWriteAdmin Capability = "member.write_admin"
	CapabilityMemberWriteOwner Capability = "member.write_owner"
	CapabilityQuotaRead        Capability = "quota.read"
	CapabilityQuotaWrite       Capability = "quota.write"
	CapabilityResourceRead     Capability = "resource.read"
	CapabilityResourceWrite    Capability = "resource.write"
	CapabilityResourceExecute  Capability = "resource.execute"
	CapabilityWorkloadWrite    Capability = "workload.write"
)

// AllCapabilities lists every defined capability. Tests iterate it to ensure
// a newly added capability always has an explicit mapping decision.
var AllCapabilities = []Capability{
	CapabilityTenantRead,
	CapabilityTenantUpdate,
	CapabilityTenantDelete,
	CapabilityTenantSuspend,
	CapabilityMemberRead,
	CapabilityMemberWrite,
	CapabilityMemberWriteAdmin,
	CapabilityMemberWriteOwner,
	CapabilityQuotaRead,
	CapabilityQuotaWrite,
	CapabilityResourceRead,
	CapabilityResourceWrite,
	CapabilityResourceExecute,
	CapabilityWorkloadWrite,
}

// Built-in roles. Roles are code constants, not database rows. The platform
// admin is a platform-level identity rather than a tenant membership role but
// participates in the same capability mapping so callers use one code path.
const (
	// MaxTenantAdmins bounds how many members of one tenant may hold an
	// administrative role: TenantOwner and TenantAdmin together. The bound is a
	// product rule enforced by the membership write path, not a capability.
	MaxTenantAdmins = 5

	// RolePlatformAdmin manages tenants and infrastructure across the platform.
	RolePlatformAdmin = "PlatformAdmin"
	// RoleTenantOwner holds all TenantAdmin capabilities plus owner transfer
	// and tenant deletion.
	RoleTenantOwner = "TenantOwner"
	// RoleTenantAdmin manages members (except owners), tenant settings, and
	// all business resources in the tenant.
	RoleTenantAdmin = "TenantAdmin"
	// RoleMember creates, modifies, and deletes business resources in the
	// tenant. Write and execute on resources created by others are further
	// restricted by handlers in the MVP.
	RoleMember = "Member"
	// RoleViewer is read-only.
	RoleViewer = "Viewer"
)

// MembershipRoles returns the role values assignable to a tenant membership.
func MembershipRoles() []string {
	return []string{RoleTenantOwner, RoleTenantAdmin, RoleMember, RoleViewer}
}

func capabilitySet(capabilities ...Capability) map[Capability]bool {
	set := make(map[Capability]bool, len(capabilities))
	for _, capability := range capabilities {
		set[capability] = true
	}
	return set
}

// roleCapabilities is the single authoritative role-to-capability mapping.
// The MVP identity derivation reuses it: the platform operator maps to
// RolePlatformAdmin, the tenant administrator to RoleTenantOwner (owner and
// admin merged in the MVP), and the regular user to RoleMember.
var roleCapabilities = map[string]map[Capability]bool{
	RolePlatformAdmin: capabilitySet(
		CapabilityTenantRead, CapabilityTenantUpdate, CapabilityTenantDelete, CapabilityTenantSuspend,
		CapabilityMemberRead, CapabilityMemberWrite, CapabilityMemberWriteAdmin, CapabilityMemberWriteOwner,
		CapabilityQuotaRead, CapabilityQuotaWrite, CapabilityResourceRead, CapabilityResourceWrite,
	),
	RoleTenantOwner: capabilitySet(
		CapabilityTenantRead, CapabilityTenantUpdate, CapabilityTenantDelete,
		CapabilityMemberRead, CapabilityMemberWrite, CapabilityMemberWriteAdmin, CapabilityMemberWriteOwner,
		CapabilityResourceRead, CapabilityResourceWrite, CapabilityResourceExecute, CapabilityWorkloadWrite,
	),
	RoleTenantAdmin: capabilitySet(
		CapabilityTenantRead, CapabilityTenantUpdate,
		CapabilityMemberRead, CapabilityMemberWrite, CapabilityMemberWriteAdmin,
		CapabilityResourceRead, CapabilityResourceWrite, CapabilityResourceExecute, CapabilityWorkloadWrite,
	),
	RoleMember: capabilitySet(
		CapabilityTenantRead, CapabilityMemberRead,
		CapabilityResourceRead, CapabilityResourceWrite, CapabilityResourceExecute, CapabilityWorkloadWrite,
	),
	RoleViewer: capabilitySet(
		CapabilityTenantRead, CapabilityMemberRead, CapabilityResourceRead,
	),
}

// IsAdministrativeRoleSet reports whether a membership holding roles consumes
// the MaxTenantAdmins budget. TenantOwner and TenantAdmin both administer the
// tenant, so either one consumes one slot; Member and Viewer do not.
func IsAdministrativeRoleSet(roles []string) bool {
	return Allows(roles, CapabilityMemberWriteAdmin)
}

// Allows reports whether any of the given roles grants the capability.
// Unknown roles grant nothing: they neither panic nor fall back to a default
// role.
func Allows(roles []string, capability Capability) bool {
	for _, role := range roles {
		if roleCapabilities[role][capability] {
			return true
		}
	}
	return false
}

// CapabilitiesOf returns the union of capabilities granted by the given
// roles, in the stable order of AllCapabilities. Unknown roles contribute
// nothing.
func CapabilitiesOf(roles []string) []Capability {
	var result []Capability
	for _, capability := range AllCapabilities {
		if Allows(roles, capability) {
			result = append(result, capability)
		}
	}
	return result
}
