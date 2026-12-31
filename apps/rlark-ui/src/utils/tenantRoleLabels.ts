import type { UserTenant } from "./tenant";
import type { Copy } from "../i18n";

export function tenantRoleLabel(role: string, c: Copy): string {
  switch (role) {
    case "PlatformAdmin":
      return c.tenant.platformAdminRole;
    case "TenantOwner":
    case "TenantAdmin":
      return c.tenant.tenantAdminRole;
    case "Member":
      return c.tenant.memberRole;
    case "Viewer":
      return c.tenant.viewerRole;
    default:
      return role;
  }
}

// Built-in roles include the capabilities of the roles below them. Preserve
// provider-specific names, whose capabilities the console cannot infer.
export function tenantRoleLabels(roles: readonly string[], c: Copy): string {
  const ordered = [
    "PlatformAdmin",
    "TenantOwner",
    "TenantAdmin",
    "Member",
    "Viewer",
  ];
  const strongest = ordered.find((role) => roles.includes(role));
  const labels = [
    strongest,
    ...new Set(roles.filter((role) => !ordered.includes(role))),
  ];
  return (
    labels
      .filter((role): role is string => !!role)
      .map((role) => tenantRoleLabel(role, c))
      .join(", ") || "—"
  );
}

// Older providers return one role in membership.role.
export function membershipRoleLabel(
  membership: UserTenant | undefined,
  c: Copy,
): string {
  const roles = membership?.roles?.length
    ? membership.roles
    : membership?.role
      ? [membership.role]
      : [];
  return tenantRoleLabels(roles, c);
}
