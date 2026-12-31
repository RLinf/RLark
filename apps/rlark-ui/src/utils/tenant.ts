// Tenant-aware client helpers. Everything here is pure so the console's
// tenant behaviour (capability gating, error classification, tenant choice)
// can be tested without a DOM or a backend.

export type TenantCapability =
  | "tenant.read"
  | "tenant.update"
  | "tenant.delete"
  | "tenant.suspend"
  | "member.read"
  | "member.write"
  | "member.write_admin"
  | "member.write_owner"
  | "quota.read"
  | "quota.write"
  | "resource.read"
  | "resource.write"
  | "resource.execute";

export type TenantStatus = "Active" | "Suspended" | "Deleting";

/** One entry of the `tenants` array returned by `GET /api/v1/users/me`. */
export interface UserTenant {
  id: string;
  username?: string;
  displayName?: string;
  role?: string;
  roles?: string[];
  capabilities?: string[];
}

export interface CurrentUser {
  tenantUsername?: string;
  id?: string;
  username?: string;
  displayName?: string;
  role?: string;
  defaultTenantId?: string;
  usernameChangedAt?: string;
  peerAdminManagement?: boolean;
  registrySelfService?: boolean;
  registrySelfServiceWrite?: boolean;
  tenantIDs?: string[];
  tenants?: UserTenant[];
}

/** The account directory and the selected tenant may use different names. */
export function tenantAccountName(
  me: CurrentUser | null,
  membership?: UserTenant,
) {
  return membership?.username || me?.tenantUsername || me?.username || "";
}

export interface TenantSummary {
  id: string;
  displayName?: string;
  description?: string;
  status?: TenantStatus;
  statusReason?: string;
  settings?: Record<string, unknown>;
  ownerUsername?: string;
  createdBy?: string;
  createdAt?: string;
  updatedAt?: string;
  revision?: number;
  namespace?: string;
}

export interface TenantMember {
  id: string;
  tenantId: string;
  subjectId: string;
  username?: string;
  subjectType?: string;
  roleEligible?: boolean;
  roles: string[];
  status?: string;
  joinedAt?: string;
  expiresAt?: string;
  createdAt?: string;
  updatedAt?: string;
  revision?: number;
}

export interface UsageBinding {
  id: string;
  tenantId: string;
  resourceKind: string;
  resourceName: string;
  bindingType: string;
  expiresAt?: string;
}

export function activeNodeBindings(bindings: UsageBinding[], now = Date.now()) {
  return bindings.filter(
    (binding) =>
      binding.resourceKind === "Node" &&
      (!binding.expiresAt || Date.parse(binding.expiresAt) > now),
  );
}

export function matchesAllocationFilter(
  selected: readonly string[],
  assigned: boolean | undefined,
) {
  if (selected.length === 0) return true;
  if (assigned === undefined) return false;
  return selected.includes(assigned ? "assigned" : "unassigned");
}

export interface TenantEvent {
  id: number;
  tenantId: string;
  type: string;
  actor?: string;
  occurredAt: string;
}

export interface TenantOverview {
  total: number;
  byRole?: Record<string, number>;
  jobs: number;
  workflows: number;
  recentEvents?: TenantEvent[];
  observedAt?: string;
  degraded?: boolean;
}

/**
 * Capability check. The console gates UI on capabilities the server reported,
 * never on role names, so a role/capability mapping change on the server does
 * not require a frontend change. An unknown capability is simply absent.
 */
export function can(
  capabilities: readonly string[] | undefined,
  capability: TenantCapability,
): boolean {
  if (!capabilities) return false;
  return capabilities.includes(capability);
}

/** Capabilities the caller holds in one tenant, or an empty list if not a member. */
export function capabilitiesOf(
  me: CurrentUser | null | undefined,
  tenantID: string,
): string[] {
  const entry = (me?.tenants || []).find((t) => t.id === tenantID);
  return entry?.capabilities ? [...entry.capabilities] : [];
}

/**
 * The switcher is only meaningful with more than one accessible tenant; with a
 * single tenant the console must look exactly like the single-tenant console.
 */
export function shouldRenderTenantSwitcher(
  tenants: readonly UserTenant[] | undefined,
): boolean {
  return (tenants?.length || 0) > 1;
}

/**
 * Picks the tenant to use for the next request. A stored selection is kept
 * only while it is still accessible; otherwise the choice is left to the
 * server (empty string), which applies default_tenant_id > last_tenant_id >
 * the only accessible tenant > the oldest one.
 */
export function pickCurrentTenant(
  me: CurrentUser | null | undefined,
  stored: string,
  loginHint = "",
): string {
  const tenants = me?.tenants || [];
  if (loginHint) {
    const matches = tenants.filter(
      (t) => t.id === loginHint || t.displayName === loginHint,
    );
    if (matches.length === 1) return matches[0].id;
  }
  if (stored && tenants.some((t) => t.id === stored)) return stored;
  if (me?.defaultTenantId && tenants.some((t) => t.id === me.defaultTenantId))
    return me.defaultTenantId;
  if (tenants.length === 1) return tenants[0].id;
  return "";
}

export function isTenantAdmin(member: TenantMember): boolean {
  return member.roles.some(
    (role) => role === "TenantAdmin" || role === "TenantOwner",
  );
}

export function activeMember(member: TenantMember, now = Date.now()): boolean {
  return (
    member.roleEligible !== false &&
    member.status === "Active" &&
    (!member.subjectType || member.subjectType === "User") &&
    (!member.expiresAt || Date.parse(member.expiresAt) > now)
  );
}

/** The console edits the public administrator role; the Gateway maintains ownership. */
export function rolesAfterAdminChange(
  member: TenantMember,
  makeAdmin: boolean,
  peerManagement: boolean,
): string[] {
  if (peerManagement) return [makeAdmin ? "TenantAdmin" : "Member"];
  const roles = member.roles.filter((role) => role !== "TenantAdmin");
  if (makeAdmin) roles.push("TenantAdmin");
  return roles.length ? roles : ["Member"];
}

export function canRenameAccount(
  changedAt: string | undefined,
  now = Date.now(),
): boolean {
  return !changedAt || now >= Date.parse(changedAt) + 7 * 24 * 60 * 60 * 1000;
}

export type TenantErrorKind =
  | "tenant-unavailable"
  | "tenant-required"
  | "tenant-suspended"
  | "not-configured"
  | "service-unavailable"
  | "conflict"
  | "not-found"
  | "other";

export interface ClassifiedError {
  kind: TenantErrorKind;
  code: string;
  reason: string;
  /** True when the message must not be presented as a permission problem. */
  objectLevel: boolean;
}

function readString(record: Record<string, unknown>, key: string): string {
  const value = record[key];
  return typeof value === "string" ? value : "";
}

/**
 * Classifies a Gateway error into the handful of outcomes the console reacts
 * to. Resolution failures (404 + `details.reason=tenant_unavailable`) are kept
 * distinct from ordinary object-level 404s: the first means "re-pick a
 * tenant", the second must never be surfaced as a permission hint, because a
 * cross-tenant read is deliberately indistinguishable from a missing object.
 */
export function classifyTenantError(
  status: number,
  body: unknown,
): ClassifiedError {
  const record =
    body && typeof body === "object" ? (body as Record<string, unknown>) : {};
  const code = readString(record, "code");
  let reason = readString(record, "reason");
  if (!reason) {
    const details = record.details;
    if (details && typeof details === "object") {
      reason = readString(details as Record<string, unknown>, "reason");
    }
  }
  const classified = (
    kind: TenantErrorKind,
    objectLevel = false,
  ): ClassifiedError => ({
    kind,
    code,
    reason,
    objectLevel,
  });
  if (code === "TENANT_REQUIRED") return classified("tenant-required");
  if (code === "TENANT_SUSPENDED") return classified("tenant-suspended");
  if (code === "NOT_CONFIGURED") return classified("not-configured");
  if (code === "SERVICE_UNAVAILABLE" || status === 503)
    return classified("service-unavailable");
  if (reason === "tenant_unavailable") return classified("tenant-unavailable");
  if (code === "CONFLICT" || status === 409) return classified("conflict");
  if (status === 404) return classified("not-found", true);
  return classified("other");
}

/** The built-in administrator name is reserved in every tenant. */
export function isReservedMemberName(name: string) {
  return name.trim() === "admin";
}

/** Only a username conflict can be corrected by choosing another member name. */
export function memberUsernameTaken(status: number, body: unknown): boolean {
  return (
    status === 409 &&
    classifyTenantError(status, body).reason === "username_taken"
  );
}

/** Selects a notice when editing the new user's details cannot resolve a denial. */
export function memberCreationBlock(status: number, body: unknown) {
  if (status !== 403) return null;
  const { code } = classifyTenantError(status, body);
  if (code === "FORBIDDEN") return "createUserForbidden";
  if (code === "TENANT_SUSPENDED") return "readOnlyBanner";
  return null;
}

/**
 * Discards a response that belongs to a superseded tenant selection. Callers
 * capture the epoch before the request and compare it on arrival; without this
 * a slow response from tenant A can land in the view of tenant B.
 */
export function isStaleEpoch(captured: number, current: number): boolean {
  return captured !== current;
}

/** The user console accepts a tenant-qualified account or the built-in default member. */
export function isUserConsoleLogin(account: string): boolean {
  return account === "user" || /^[^@\s]+@[^@\s]+$/.test(account);
}

/** Username: starts with a letter, at most 31 characters of letters, digits, underscores. */
export function validateUsername(name: string): boolean {
  return /^[A-Za-z][A-Za-z0-9_]{0,30}$/.test(name);
}

/**
 * Password: 8–20 characters containing at least three of uppercase, lowercase,
 * digit, and special character (.\~!@#$%^&*-_+=).
 */
export function validatePassword(password: string): boolean {
  if (password.length < 8 || password.length > 20) return false;
  const classes = [/[A-Z]/, /[a-z]/, /[0-9]/, /[.\\~!@#$%^&*\-_+=]/].filter(
    (re) => re.test(password),
  ).length;
  return classes >= 3;
}
