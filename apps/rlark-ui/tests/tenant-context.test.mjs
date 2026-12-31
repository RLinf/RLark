import assert from "node:assert/strict";
import test from "node:test";

import {
  AUTH_TENANT_KEY,
  TENANT_CHANGED_EVENT,
  TENANT_HEADER,
  clearAuthSession,
  clearCurrentTenant,
  currentTenantEpoch,
  readCurrentTenant,
  request,
  storeAuthSession,
  writeCurrentTenant,
} from "../dist/test/api.js";
import { tenantsApi, usersApi } from "../dist/test/backend.js";
import {
  can,
  capabilitiesOf,
  classifyTenantError,
  isStaleEpoch,
  pickCurrentTenant,
  shouldRenderTenantSwitcher,
  validatePassword,
  validateUsername,
} from "../dist/test/utils/tenant.js";

function storage() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

function install() {
  const events = [];
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent: (event) => events.push(event.type) };
  return events;
}

function jsonResponse(body) {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

test("the selected tenant travels on every authenticated request", async () => {
  install();
  storeAuthSession("jwt-token", "user");
  writeCurrentTenant("tenant-a");
  const seen = [];
  globalThis.fetch = async (_input, init) => {
    seen.push(init.headers.get(TENANT_HEADER));
    return new Response(null, { status: 200 });
  };

  await request("/api/v1/jobs");
  assert.deepEqual(seen, ["tenant-a"]);
});

// A caller that already knows which tenant owns the object must win: the
// console never overwrites an explicit scope with the sidebar selection.
test("an explicit tenant header is not overwritten by the selection", async () => {
  install();
  storeAuthSession("jwt-token", "user");
  writeCurrentTenant("tenant-a");
  let header = "";
  globalThis.fetch = async (_input, init) => {
    header = init.headers.get(TENANT_HEADER);
    return new Response(null, { status: 200 });
  };

  await request("/api/v1/jobs", { headers: { [TENANT_HEADER]: "tenant-b" } });
  assert.equal(header, "tenant-b");
});

test("clearing the tenant drops the header and leaves the choice to the server", async () => {
  const events = install();
  storeAuthSession("jwt-token", "user");
  writeCurrentTenant("tenant-a");
  clearCurrentTenant();
  assert.equal(readCurrentTenant(), "");
  assert.equal(sessionStorage.getItem(AUTH_TENANT_KEY), null);
  assert.deepEqual(
    events.filter((type) => type === TENANT_CHANGED_EVENT).length,
    2,
  );

  let hasHeader = true;
  globalThis.fetch = async (_input, init) => {
    hasHeader = init.headers.has(TENANT_HEADER);
    return new Response(null, { status: 200 });
  };
  await request("/api/v1/jobs");
  assert.equal(hasHeader, false);
});

test("every tenant switch advances the epoch, a no-op switch does not", () => {
  install();
  const start = currentTenantEpoch();
  const first = writeCurrentTenant("tenant-a");
  assert.equal(first, start + 1);
  assert.equal(writeCurrentTenant("tenant-a"), first);
  assert.equal(writeCurrentTenant("tenant-b"), first + 1);
});

test("signing out forgets the stored tenant", () => {
  install();
  storeAuthSession("jwt-token", "user");
  writeCurrentTenant("tenant-a");
  clearAuthSession();
  assert.equal(sessionStorage.getItem(AUTH_TENANT_KEY), null);
  assert.equal(readCurrentTenant(), "");
});

test("a tenant update sends its revision as an If-Match precondition", async () => {
  install();
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), init });
    return jsonResponse({ id: "tenant-a" });
  };

  await tenantsApi.update("tenant-a", { displayName: "Team A" }, 7);
  await tenantsApi.update("tenant-a", { displayName: "Team A" });

  assert.equal(calls[0].init.method, "PATCH");
  assert.equal(calls[0].init.headers.get("If-Match"), "7");
  assert.equal(calls[1].init.headers.has("If-Match"), false);
});

test("member and event reads unwrap the gateway list envelope", async () => {
  install();
  globalThis.fetch = async (input) =>
    String(input).includes("/events")
      ? jsonResponse({ items: [{ id: 1, type: "TenantCreated" }] })
      : jsonResponse({ items: [{ id: "m-1", roles: ["tenant-admin"] }] });

  const members = await tenantsApi.members("tenant-a");
  const events = await tenantsApi.events("tenant-a", 20);
  assert.deepEqual(members.items?.[0].roles, ["tenant-admin"]);
  assert.equal(events.items?.[0].type, "TenantCreated");
});

test("gateway tenant errors are classified into the console's reactions", () => {
  assert.equal(
    classifyTenantError(403, { code: "TENANT_REQUIRED" }).kind,
    "tenant-required",
  );
  assert.equal(
    classifyTenantError(403, { code: "TENANT_SUSPENDED" }).kind,
    "tenant-suspended",
  );
  assert.equal(
    classifyTenantError(501, { code: "NOT_CONFIGURED" }).kind,
    "not-configured",
  );
  assert.equal(classifyTenantError(503, {}).kind, "service-unavailable");
  assert.equal(classifyTenantError(409, { code: "CONFLICT" }).kind, "conflict");
});

// A cross-tenant read is deliberately indistinguishable from a missing object,
// so an object-level 404 must never be rendered as a permission hint, while a
// resolution 404 must push the user back to the tenant choice.
test("a resolution 404 and an object 404 are kept apart", () => {
  const resolution = classifyTenantError(404, {
    code: "NOT_FOUND",
    details: { reason: "tenant_unavailable" },
  });
  assert.equal(resolution.kind, "tenant-unavailable");
  assert.equal(resolution.objectLevel, false);

  const object = classifyTenantError(404, { code: "NOT_FOUND" });
  assert.equal(object.kind, "not-found");
  assert.equal(object.objectLevel, true);
});

test("capability checks read the server-reported capabilities, not role names", () => {
  const me = {
    tenants: [
      { id: "tenant-a", roles: ["tenant-admin"], capabilities: ["tenant.read", "member.write"] },
      { id: "tenant-b", roles: ["tenant-viewer"], capabilities: ["tenant.read"] },
    ],
  };
  assert.deepEqual(capabilitiesOf(me, "tenant-a"), ["tenant.read", "member.write"]);
  assert.deepEqual(capabilitiesOf(me, "tenant-missing"), []);
  assert.equal(can(capabilitiesOf(me, "tenant-b"), "member.write"), false);
  assert.equal(can(capabilitiesOf(me, "tenant-b"), "tenant.read"), true);
  assert.equal(can(undefined, "tenant.read"), false);
});

test("a single accessible tenant keeps the console switcher hidden", () => {
  assert.equal(shouldRenderTenantSwitcher([{ id: "tenant-a" }]), false);
  assert.equal(shouldRenderTenantSwitcher([]), false);
  assert.equal(shouldRenderTenantSwitcher(undefined), false);
  assert.equal(
    shouldRenderTenantSwitcher([{ id: "tenant-a" }, { id: "tenant-b" }]),
    true,
  );
});

test("an inaccessible stored tenant defers the choice to the server", () => {
  const me = { tenants: [{ id: "tenant-a" }, { id: "tenant-b" }] };
  assert.equal(pickCurrentTenant(me, "tenant-b"), "tenant-b");
  assert.equal(pickCurrentTenant(me, "tenant-gone"), "");
  assert.equal(pickCurrentTenant({ tenants: [{ id: "only" }] }, ""), "only");
  assert.equal(pickCurrentTenant(null, "tenant-a"), "");
});

test("a response captured under a superseded tenant is stale", () => {
  assert.equal(isStaleEpoch(3, 3), false);
  assert.equal(isStaleEpoch(3, 4), true);
});

test("usernames follow the tenant-name rules", () => {
  assert.equal(validateUsername("alice"), true);
  assert.equal(validateUsername("Alice_01"), true);
  assert.equal(validateUsername("a"), true);
  assert.equal(validateUsername(""), false);
  assert.equal(validateUsername("1alice"), false);
  assert.equal(validateUsername("alice-bob"), false);
  assert.equal(validateUsername("a".repeat(32)), false);
  assert.equal(validateUsername("a".repeat(31)), true);
});

test("passwords require 8-20 characters across three character classes", () => {
  assert.equal(validatePassword("Abcdef12"), true);
  assert.equal(validatePassword("Abcde1!@"), true);
  assert.equal(validatePassword("Abcdefg1"), true);
  assert.equal(validatePassword("Ab1!"), false);
  assert.equal(validatePassword("abcdefgh1"), false);
  assert.equal(validatePassword("ABCDEFG1"), false);
  assert.equal(validatePassword("Abcdef12".repeat(3)), false);
  assert.equal(validatePassword("A1".repeat(10)), false);
});

test("the user administration API targets the gateway user endpoints", async () => {
  install();
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), init });
    return jsonResponse({ id: "ac-0000000000000001", username: "alice" });
  };

  await usersApi.list();
  await usersApi.create("alice", "Abcdef12", "Alice");
  await usersApi.remove("alice");

  assert.equal(calls[0].input, "/api/v1/users");
  assert.equal(calls[1].init.method, "POST");
  assert.deepEqual(JSON.parse(calls[1].init.body), {
    username: "alice",
    password: "Abcdef12",
    displayName: "Alice",
  });
  assert.equal(calls[2].input, "/api/v1/users/alice");
  assert.equal(calls[2].init.method, "DELETE");
});

test("first login keeps only the requested tenant hint and replaces the restricted token after rotation", async () => {
  install();
  const { storeUserLogin, LOGIN_TENANT_HINT_KEY, PASSWORD_CHANGE_KEY, AUTH_TOKEN_KEY } = await import("../dist/test/api.js");
  const { currentUserApi } = await import("../dist/test/backend.js");
  storeAuthSession("previous", "user");
  writeCurrentTenant("old-id");
  storeUserLogin({ ok: true, role: "user", token: "temporary", mustChangePassword: true }, "alice@North");
  assert.equal(readCurrentTenant(), "");
  assert.equal(sessionStorage.getItem(PASSWORD_CHANGE_KEY), "1");
  const profile = { tenants: [{ id: "south", displayName: "South" }, { id: "north", displayName: "North" }], defaultTenantId: "south" };
  assert.equal(pickCurrentTenant(profile, "south", sessionStorage.getItem(LOGIN_TENANT_HINT_KEY)), "north");
  const requests = [];
  globalThis.fetch = async (url, init) => {
    requests.push([url, init.headers.get("Authorization")]);
    return jsonResponse({ ok: true, token: "renewed" });
  };
  await currentUserApi.changePassword("oldSecret", "newSecret");
  await currentUserApi.me();
  assert.equal(sessionStorage.getItem(PASSWORD_CHANGE_KEY), null);
  assert.equal(sessionStorage.getItem(AUTH_TOKEN_KEY), "renewed");
  assert.deepEqual(requests, [["/api/v1/users/me/password", "Bearer temporary"], ["/api/v1/users/me", "Bearer renewed"]]);
});

test("rejected password change retains the original restricted session", async () => {
  install();
  const { storeUserLogin, PASSWORD_CHANGE_KEY, AUTH_TOKEN_KEY } = await import("../dist/test/api.js");
  const { currentUserApi } = await import("../dist/test/backend.js");
  storeUserLogin({ role: "user", token: "temporary", mustChangePassword: true }, "alice");
  globalThis.fetch = async () => new Response("wrong current password", { status: 403 });
  await assert.rejects(currentUserApi.changePassword("wrong", "next"), /wrong current password/);
  assert.equal(sessionStorage.getItem(PASSWORD_CHANGE_KEY), "1");
  assert.equal(sessionStorage.getItem(AUTH_TOKEN_KEY), "temporary");
});

test("tenant and member provisioning include the initial password only for a new account", async () => {
  install();
  const requests = [];
  globalThis.fetch = async (url, init) => {
    requests.push([url, JSON.parse(init.body)]);
    return jsonResponse({});
  };
  await tenantsApi.create("North", "owner", "", "initial");
  await tenantsApi.addMember("north", "newbie", ["Member"], "initial");
  await tenantsApi.addMember("north", "existing", ["Member"]);
  assert.deepEqual(requests, [
    ["/api/v1/tenants", { displayName: "North", ownerUsername: "owner", description: "", initialPassword: "initial" }],
    ["/api/v1/tenants/north/members", { username: "newbie", roles: ["Member"], initialPassword: "initial" }],
    ["/api/v1/tenants/north/members", { username: "existing", roles: ["Member"] }],
  ]);
});

test("member admin counts, rename cooldown and active node allocation use the server fields", async () => {
  const { isTenantAdmin, canRenameAccount, activeNodeBindings } = await import("../dist/test/utils/tenant.js");
  assert.equal([{roles:["TenantOwner"]}, {roles:["TenantAdmin","TenantOwner"]}, {roles:["Member"]}].filter(isTenantAdmin).length, 2);
  const start = "2026-01-01T00:00:00Z";
  assert.equal(canRenameAccount(start, Date.parse("2026-01-07T23:59:59Z")), false);
  assert.equal(canRenameAccount(start, Date.parse("2026-01-08T00:00:00Z")), true);
  const bindings = [{resourceKind:"Node", resourceName:"kept"}, {resourceKind:"Domain"}, {resourceKind:"Node", resourceName:"expired", expiresAt: start}];
  assert.deepEqual(activeNodeBindings(bindings, Date.parse(start)), [bindings[0]]);
});

test("peer administrator edits use a public role and the revision read from the directory", async () => {
  const { activeMember, rolesAfterAdminChange } = await import("../dist/test/utils/tenant.js");
  const first = { id: "m-first", status: "Active", roles: ["TenantOwner"], revision: 12 };
  const second = { id: "m-second", status: "Active", roles: ["Member"] };
  assert.equal(activeMember(first), true);
  assert.equal(activeMember({ ...first, roleEligible: false }), false);
  assert.equal(activeMember({ ...first, status: "Suspended" }), false);
  assert.equal(activeMember({ ...first, expiresAt: "2025-01-01T00:00:00Z" }), false);
  assert.deepEqual(rolesAfterAdminChange(second, true, true), ["TenantAdmin"]);
  assert.deepEqual(rolesAfterAdminChange(first, false, true), ["Member"]);
  assert.deepEqual(rolesAfterAdminChange({ ...second, roles: ["ProjectLead", "TenantAdmin"] }, false, false), ["ProjectLead"]);
  install();
  let sent;
  globalThis.fetch = async (url, init) => {
    sent = [url, init.method, new Headers(init.headers).get("If-Match"), JSON.parse(init.body)];
    return jsonResponse({});
  };
  await tenantsApi.updateMember("t-one", first.id, rolesAfterAdminChange(first, false, true), first.revision);
  assert.deepEqual(sent, ["/api/v1/tenants/t-one/members/m-first", "PATCH", "12", { roles: ["Member"] }]);
});
