import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

function source(path) {
  return readFileSync(new URL(`../src/${path}`, import.meta.url), "utf8");
}

const apiSource = source("api.ts");
const appSource = source("App.tsx");
const sessionSource = source("useTenantSession.ts");
const tenantPages = source("pages/Tenant.tsx");
const adminTenants = source("admin/Tenants.tsx");

test("admin navigation places tenants between the dashboard and cluster management", () => {
  const navigation = source("constants.ts").split("export const adminNavItems:")[1];
  const ids = Array.from(navigation.matchAll(/\bid: "([^"]+)"/g), (m) => m[1]);
  assert.deepEqual(ids.slice(0, 3), ["dashboard", "tenants", "clusters"]);
});

test("the tenant list starts with the interactive ID followed by its display name", () => {
  const headers = Array.from(adminTenants.matchAll(/<th scope="col">\{c\.tenant\.(\w+)\}<\/th>/g), (m) => m[1]);
  assert.deepEqual(headers.slice(0, 2), ["tenantId", "tenantName"]);
  const row = adminTenants.split("<tr key={tenant.id}>")[1].split("</tr>")[0];
  const cells = Array.from(row.matchAll(/<td>([\s\S]*?)<\/td>/g), (m) => m[1]);
  assert.match(cells[0], /onSelect\(tenant\.id\)/);
  assert.match(cells[0], /copyText\(tenant\.id\)/);
  assert.match(cells[1], /tenant\.displayName/);
});

// The tenant header is attached inside the shared authenticated fetch, so no
// caller can forget it, and an explicit header still wins.
test("the tenant header is injected by the shared request path", () => {
  assert.match(apiSource, /const tenant = readCurrentTenant\(\);/);
  assert.match(
    apiSource,
    /if \(tenant && !headers\.has\(TENANT_HEADER\)\) \{\s*headers\.set\(TENANT_HEADER, tenant\);/,
  );
});

// A deployment without the tenant system must look exactly like before: no
// switcher, no tenant navigation, no banner, and no capability gating.
test("NOT_CONFIGURED turns the whole tenant console off", () => {
  assert.match(
    sessionSource,
    /if \(classified\.kind === "not-configured"\)[\s\S]{0,200}setEnabled\(false\)/,
  );
  assert.match(sessionSource, /!enabled \|\| can\(capabilities, capability\)/);
  assert.match(
    appSource,
    /\.filter\(\(item\) => item\.id !== "users" \|\| tenant\.enabled\)/,
  );
});

test("the platform console keeps the workspace selected at sign-in", () => {
  assert.doesNotMatch(appSource, /<TenantSwitcher|<TenantSettingsPage/);
});

test("account load failures block the workspace until a successful retry", () => {
  assert.match(sessionSource, /: classifyTenantError\(503, null\)/);
  assert.match(sessionSource, /const ready = loggedIn && sessionLoaded && !loading && !error/);
  assert.match(sessionSource, /needsTenant: ready && enabled && tenants.length === 0/);
  assert.match(sessionSource, /ready && \(!enabled \|\| can/);
  assert.match(appSource, /if \(tenant.error && !tenantRequired\)[\s\S]*?onRetry=\{tenant.reload\}/);
  assert.match(appSource, /!tenantRequired && !tenant.error && page === "no-tenant"[\s\S]*?navigate\("overview"/);
});

// Without a usable tenant every page would retry a request that cannot
// succeed, so both an empty membership list and TENANT_REQUIRED land on the
// dedicated empty state instead.
test("a missing tenant redirects to the no-tenant page", () => {
  assert.match(
    appSource,
    /tenant\.needsTenant \|\| tenant\.error\?\.kind === "tenant-required"/,
  );
  assert.match(appSource, /navigate\("no-tenant", undefined, \{ replace: true \}\)/);
  assert.match(appSource, /page === "no-tenant" && <NoTenantPage/);
});

test("tenant pages gate on capabilities rather than role names", () => {
  assert.match(
    tenantPages,
    /const canWrite = can\(capabilities, "member\.write"\) && !suspended;/,
  );
  assert.match(tenantPages, /const canManageAdmins = can\(capabilities, "member\.write_admin"\) && !suspended;/);
  assert.doesNotMatch(tenantPages, /role === "tenant-admin"/);
  assert.doesNotMatch(tenantPages, /roles\.includes\("tenant-admin"\)/);
});

// A slow response from the previous tenant must never be rendered under the
// newly selected one.
test("tenant reads discard responses from a superseded tenant", () => {
  assert.match(tenantPages, /const captured = epoch;/);
  assert.match(tenantPages, /isStaleEpoch\(captured, epoch\)\) return;/);
});

// Tenant identifiers are server-assigned; an operator-supplied id would let
// the console pick an identity the server owns.
test("the admin create form collects a display name and owner, not an id", () => {
  assert.match(adminTenants, /name="displayName"/);
  assert.match(adminTenants, /name="owner"/);
  assert.doesNotMatch(adminTenants, /name="tenantId"/);
  assert.match(adminTenants, /<code>\{tenant\.id\}<\/code>/);
});

test("tenant creation links naming conflicts to their respective fields and keeps the rule hints visible", () => {
  assert.match(adminTenants, /reason === "tenant_name_taken"\) \{\s*setNameError\(\{ field: "displayName", message: "nameTaken" \}\)/);
  assert.match(adminTenants, /reason === "username_taken"\) \{\s*setNameError\(\{ field: "owner", message: "ownerNameTaken" \}\)/);
  assert.match(adminTenants, /!validateUsername\(displayName\)\) \{\s*setNameError\(\{ field: "displayName", message: "tenantNameRule" \}\)/);
  assert.match(adminTenants, /!validateUsername\(owner\)\) \{\s*setNameError\(\{ field: "owner", message: "usernameRule" \}\)/);
  for (const id of ["tenant-name", "tenant-owner"]) {
    assert.ok(adminTenants.includes(`"${id}-error ${id}-hint"`));
    assert.ok(adminTenants.includes(`id="${id}-error"`));
    assert.ok(adminTenants.includes(`id="${id}-hint"`));
  }
});

test("the operator and member forms create fresh accounts", () => {
  assert.doesNotMatch(adminTenants, /tenantsApi\.(suspend|resume)\(/);
  assert.match(adminTenants, /required\s+name="password"/);
  assert.doesNotMatch(tenantPages, /tenantsApi\.(removeMember|transferOwner)\(/);
  assert.match(tenantPages, /\[TENANT_MEMBER_ROLE\],\s*password,/);
});

test("rejected tenant and member writes leave the form available for correction", () => {
  assert.match(adminTenants, /await tenantsApi\.create\([\s\S]*?setDialog\(false\);[\s\S]*?catch \(err\) \{[\s\S]*?setDialogError\(message\(err\)\);/);
  assert.match(tenantPages, /await tenantsApi\.addMember\([\s\S]*?onSaved\(\);\s*\} catch \(err\) \{\s*setError\(/);
});

test("allocated node errors are scoped to that panel and an empty binding list skips inventory", () => {
  const detail = source("admin/TenantDetail.tsx");
  assert.match(detail, /if \(signal\.aborted \|\| !names\.size\) return \[\];\s*const inventory = await nodesApi\.list\(\);/);
  assert.match(detail, /read\(allocatedNodes\(\), setNodes, setNodeError\)/);
  assert.match(detail, /\{nodeError && \(\s*<p className="cert-error" role="alert">\s*\{nodeError\}/);
  assert.match(detail, /!nodeError && !filtered\.length/);
});
