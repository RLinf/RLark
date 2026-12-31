package tenant

import "testing"

// roleMatrix is the expected role-to-capability truth table. Every built-in
// role and every capability must appear so that a newly added capability
// without an explicit mapping decision fails the test.
var roleMatrix = map[string]map[Capability]bool{
	RolePlatformAdmin: {
		CapabilityTenantRead: true, CapabilityTenantUpdate: true, CapabilityTenantDelete: true,
		CapabilityTenantSuspend: true, CapabilityMemberRead: true, CapabilityMemberWrite: true,
		CapabilityMemberWriteAdmin: true, CapabilityMemberWriteOwner: true, CapabilityQuotaRead: true,
		CapabilityQuotaWrite: true, CapabilityResourceRead: true, CapabilityResourceWrite: true,
		CapabilityResourceExecute: false, CapabilityWorkloadWrite: false,
	},
	RoleTenantOwner: {
		CapabilityTenantRead: true, CapabilityTenantUpdate: true, CapabilityTenantDelete: true,
		CapabilityTenantSuspend: false, CapabilityMemberRead: true, CapabilityMemberWrite: true,
		CapabilityMemberWriteAdmin: true, CapabilityMemberWriteOwner: true, CapabilityQuotaRead: false,
		CapabilityQuotaWrite: false, CapabilityResourceRead: true, CapabilityResourceWrite: true,
		CapabilityResourceExecute: true, CapabilityWorkloadWrite: true,
	},
	RoleTenantAdmin: {
		CapabilityTenantRead: true, CapabilityTenantUpdate: true, CapabilityTenantDelete: false,
		CapabilityTenantSuspend: false, CapabilityMemberRead: true, CapabilityMemberWrite: true,
		CapabilityMemberWriteAdmin: true, CapabilityMemberWriteOwner: false, CapabilityQuotaRead: false,
		CapabilityQuotaWrite: false, CapabilityResourceRead: true, CapabilityResourceWrite: true,
		CapabilityResourceExecute: true, CapabilityWorkloadWrite: true,
	},
	RoleMember: {
		CapabilityTenantRead: true, CapabilityTenantUpdate: false, CapabilityTenantDelete: false,
		CapabilityTenantSuspend: false, CapabilityMemberRead: true, CapabilityMemberWrite: false,
		CapabilityMemberWriteAdmin: false, CapabilityMemberWriteOwner: false, CapabilityQuotaRead: false,
		CapabilityQuotaWrite: false, CapabilityResourceRead: true, CapabilityResourceWrite: true,
		CapabilityResourceExecute: true, CapabilityWorkloadWrite: true,
	},
	RoleViewer: {
		CapabilityTenantRead: true, CapabilityTenantUpdate: false, CapabilityTenantDelete: false,
		CapabilityTenantSuspend: false, CapabilityMemberRead: true, CapabilityMemberWrite: false,
		CapabilityMemberWriteAdmin: false, CapabilityMemberWriteOwner: false, CapabilityQuotaRead: false,
		CapabilityQuotaWrite: false, CapabilityResourceRead: true, CapabilityResourceWrite: false,
		CapabilityResourceExecute: false, CapabilityWorkloadWrite: false,
	},
}

func TestAllowsFullMatrix(t *testing.T) {
	for role, expectations := range roleMatrix {
		for _, capability := range AllCapabilities {
			want, mapped := expectations[capability]
			if !mapped {
				t.Fatalf("capability %q has no explicit expectation for role %q; update the matrix", capability, role)
			}
			if got := Allows([]string{role}, capability); got != want {
				t.Errorf("Allows([%q], %q) = %v, want %v", role, capability, got, want)
			}
		}
		if len(expectations) != len(AllCapabilities) {
			t.Errorf("role %q matrix lists %d capabilities, want %d", role, len(expectations), len(AllCapabilities))
		}
	}
}

// TestAllowsMVPIdentities covers the MVP identity-to-capability derivation:
// the operator manages infrastructure while tenant identities operate workloads.
func TestAllowsMVPIdentities(t *testing.T) {
	operator := []string{RolePlatformAdmin}
	if !Allows(operator, CapabilityResourceWrite) || Allows(operator, CapabilityWorkloadWrite) || Allows(operator, CapabilityResourceExecute) {
		t.Error("platform admin must be able to manage infrastructure without operating tenant workloads")
	}
	tenantAdmin := []string{RoleTenantOwner}
	for _, capability := range []Capability{
		CapabilityTenantRead, CapabilityTenantUpdate,
		CapabilityMemberRead, CapabilityMemberWrite, CapabilityMemberWriteAdmin,
		CapabilityResourceRead, CapabilityResourceWrite, CapabilityResourceExecute, CapabilityWorkloadWrite,
	} {
		if !Allows(tenantAdmin, capability) {
			t.Errorf("tenant administrator missing capability %q", capability)
		}
	}
	if Allows(tenantAdmin, CapabilityQuotaWrite) {
		t.Error("tenant administrator must not hold quota.write")
	}
	member := []string{RoleMember}
	for _, capability := range []Capability{CapabilityTenantRead, CapabilityMemberRead, CapabilityResourceRead, CapabilityResourceWrite, CapabilityResourceExecute, CapabilityWorkloadWrite} {
		if !Allows(member, capability) {
			t.Errorf("regular user missing capability %q", capability)
		}
	}
	for _, capability := range []Capability{CapabilityTenantUpdate, CapabilityMemberWrite, CapabilityTenantDelete} {
		if Allows(member, capability) {
			t.Errorf("regular user must not hold capability %q", capability)
		}
	}
}

func TestAllowsUnknownRole(t *testing.T) {
	for _, roles := range [][]string{nil, {}, {"Unknown"}, {"", "nobody"}} {
		for _, capability := range AllCapabilities {
			if Allows(roles, capability) {
				t.Errorf("Allows(%v, %q) = true, want false", roles, capability)
			}
		}
	}
	// Unknown roles mixed with known roles still grant the known set only.
	if !Allows([]string{"Unknown", RoleViewer}, CapabilityTenantRead) {
		t.Error("known role alongside unknown role should still grant its capabilities")
	}
	if Allows([]string{"Unknown", RoleViewer}, CapabilityResourceWrite) {
		t.Error("unknown role must not escalate beyond known roles")
	}
}

func TestCapabilitiesOf(t *testing.T) {
	got := CapabilitiesOf([]string{RoleViewer})
	want := []Capability{CapabilityTenantRead, CapabilityMemberRead, CapabilityResourceRead}
	if len(got) != len(want) {
		t.Fatalf("CapabilitiesOf(Viewer) = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("CapabilitiesOf(Viewer) = %v, want %v", got, want)
		}
	}
	if caps := CapabilitiesOf([]string{"Unknown"}); len(caps) != 0 {
		t.Fatalf("CapabilitiesOf(Unknown) = %v, want empty", caps)
	}
}
