import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";
import { before, after, test } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

let server, pages, UsersPage, navItems, parseRoute, copy, tenantRoleLabels;
before(async () => {
  server = await createServer({ server: { middlewareMode: true, hmr: false } });
  pages = await server.ssrLoadModule("/src/pages/Tenant.tsx");
  ({ navItems } = await server.ssrLoadModule("/src/constants.ts"));
  ({ parseRoute } = await server.ssrLoadModule("/src/utils/route.ts"));
  ({ UsersPage } = await server.ssrLoadModule("/src/pages/Users.tsx"));
  ({ copy } = await server.ssrLoadModule("/src/i18n.ts"));
  ({ tenantRoleLabels } = await server.ssrLoadModule(
    "/src/utils/tenantRoleLabels.ts",
  ));
});
after(() => server?.close());

test("reserved admin is distinct from a duplicate tenant member", async () => {
  const { isReservedMemberName } = await server.ssrLoadModule("/src/utils/tenant.ts");
  for (const name of ["admin", " admin "]) assert.equal(isReservedMemberName(name), true);
  for (const name of ["user", "admin1", "tenant_admin", ""]) assert.equal(isReservedMemberName(name), false);
  assert.match(copy.zh.tenant.reservedAdminName, /admin.*保留/);
  assert.match(copy.en.tenant.reservedAdminName, /admin.*reserved/);
});

function view(page, overrides) {
  return renderToStaticMarkup(
    createElement(page, {
      copy: copy.en,
      tenantID: "te-test",
      epoch: 1,
      capabilities: [],
      suspended: false,
      ...overrides,
    }),
  );
}

test("the Users sidebar points to two distinct pages and gates the directory link", () => {
  const group = navItems.find((item) => item.id === "users");
  assert.deepEqual(group.children.map(({ label, capability }) => [copy.zh.nav[label], capability]), [
    ["账号管理", undefined],
    ["访问控制", "member.read"],
  ]);
  assert.equal(copy.en.nav[group.children[0].label], "Account Management");
  for (const child of group.children) {
    assert.deepEqual(parseRoute(`/users/${child.section}`), { page: "users", sub: child.section });
  }
  assert.equal(parseRoute("/users").sub, group.children[0].section);
});

function renderSection(c, section, capabilities, enabled = true, overrides = {}) {
  const tenant = {
    enabled,
    tenantID: "te-test",
    epoch: 1,
    tenants: [
      { id: "te-test", displayName: "Lab", roles: ["Member", "TenantAdmin", "ProjectLead"] },
      { id: "te-other", displayName: "Second lab", roles: ["TenantOwner"] },
    ],
    me: { id: "u-test", username: "Alex" },
    capabilities,
    allow: (capability) => capabilities.includes(capability),
    suspended: false,
    reload() {},
    ...overrides,
  };
  return renderToStaticMarkup(createElement(UsersPage, { copy: c, tenant, section }));
}

test("user management combines the selected membership, user information and sign-in information", () => {
  for (const c of Object.values(copy)) {
    const html = renderSection(c, "account", ["tenant.read", "member.read"]);
    assert.ok(html.includes("Alex@Lab"));
    assert.ok(html.includes(c.tenant.tenantAdminRole + ", ProjectLead"));
    assert.ok(!html.includes(c.tenant.tenantOwnerRole));
    assert.ok(!html.includes(c.tenant.activityStats));
    assert.ok(!html.includes(c.tenant.recentEvents));
    assert.ok(html.includes(c.account.basicInfo));
    assert.ok(!html.includes(c.tenant.noEvents));
    assert.ok(!html.includes(c.tenant.searchMembers));
    const profileOnly = renderSection(c, "account", []);
    assert.ok(profileOnly.includes(c.account.profile));
    assert.ok(!profileOnly.includes(c.tenant.activityStats));
    assert.equal(tenantRoleLabels(["TenantOwner", "TenantAdmin"], c), c.tenant.tenantAdminRole);
    assert.equal(tenantRoleLabels(["Custom"], c), "Custom");
  }
});

test("the account page copies the selected membership login after a local rename", () => {
  const html = renderSection(copy.zh, "account", [], true, {
    me: { id: "u-test", username: "directory123" },
    tenants: [
      { id: "te-other", username: "otherLocal", displayName: "South" },
      { id: "te-test", username: "localName", displayName: "North" },
    ],
  });
  assert.ok(html.includes("localName@North"));
  assert.ok(!html.includes("directory123"));
  assert.ok(!html.includes("otherLocal"));
});

test("access control has its own page and enforces the same capability on a direct link", () => {
  const c = copy.en;
  const list = renderSection(c, "access", ["member.read"]);
  assert.ok(list.includes(c.tenant.searchMembers));
  assert.ok(!list.includes(c.account.profile));
  assert.ok(!list.includes(c.tenant.createUser));
  assert.ok(renderSection(c, "access", ["member.read", "member.write"]).includes(c.tenant.createUser));
  assert.ok(renderSection(c, "access", []).includes(c.tenant.unavailableSection));
  assert.ok(renderSection(c, "missing", []).includes(c.tenant.unavailableSection));
  assert.ok(renderSection(c, "account", [], false).includes(c.tenant.notConfigured));
});

test("create user identifies only tenant username conflicts and suggests a different name", async () => {
  const { memberUsernameTaken } = await server.ssrLoadModule("/src/utils/tenant.ts");
  const conflict = { code: "CONFLICT", details: { reason: "username_taken" } };
  assert.equal(memberUsernameTaken(409, conflict), true);
  assert.equal(memberUsernameTaken(409, { reason: "username_taken" }), true);
  assert.equal(memberUsernameTaken(403, conflict), false);
  assert.equal(memberUsernameTaken(409, { code: "CONFLICT" }), false);
  assert.equal(memberUsernameTaken(409, { details: { reason: "admin_limit" } }), false);
  assert.equal(memberUsernameTaken(409, { message: "username is already in use" }), false);
  assert.match(copy.zh.tenant.memberUsernameTaken, /当前租户.*已.*使用.*其他用户名/);
  assert.match(copy.en.tenant.memberUsernameTaken, /already.*in this tenant.*another username/i);
});

test("create user explains lost access without exposing the gateway capability", async () => {
  const { memberCreationBlock } = await server.ssrLoadModule("/src/utils/tenant.ts");
  const denied = memberCreationBlock(403, {
    code: "FORBIDDEN",
    message: "caller role does not grant member.write",
  });
  assert.equal(denied, memberCreationBlock(403, { code: "FORBIDDEN" }));
  assert.match(copy.zh.tenant[denied], /没有.*创建用户.*权限.*租户管理员/);
  assert.match(copy.en.tenant[denied], /permission to create users.*tenant administrator/);
  for (const c of Object.values(copy)) {
    assert.doesNotMatch(c.tenant[denied], /member\.write|FORBIDDEN/);
    assert.equal(c.tenant[memberCreationBlock(403, { code: "TENANT_SUSPENDED" })], c.tenant.readOnlyBanner);
  }
  assert.equal(memberCreationBlock(403, { code: "TENANT_REQUIRED" }), null);
  assert.equal(memberCreationBlock(404, { code: "FORBIDDEN" }), null);
  assert.equal(memberCreationBlock(409, { code: "CONFLICT" }), null);
});

test("access controls follow capabilities and suspension; a readable list does not grant write actions", () => {
  const readOnly = ["member.read"];
  const admin = [...readOnly, "member.write", "member.write_admin"];
  for (const [capabilities, suspended, canWrite] of [
    [readOnly, false, false],
    [admin, false, true],
    [admin, true, false],
  ]) {
    const html = view(pages.TenantMembersPage, { capabilities, suspended });
    assert.ok(html.includes(copy.en.tenant.membersTitle));
    assert.ok(html.includes(copy.en.tenant.searchMembers));
    assert.equal(html.includes(copy.en.tenant.createUser), canWrite);
    assert.ok(!html.includes(copy.en.tenant.addExistingMember));
    assert.equal(html.includes(copy.en.tenant.readOnlyBanner), suspended);
    assert.ok(html.includes(copy.en.tenant.loading));
    assert.ok(!html.includes(copy.en.tenant.noMembers));
  }
  assert.equal(
    view(pages.TenantMembersPage, { capabilities: ["member.write"] }),
    "",
  );
});

test("directory search controls share the same labelled search box as platform toolbars", async () => {
  const shared = await readFile(
    new URL("../src/components/shared.tsx", import.meta.url),
    "utf8",
  );
  const access = await readFile(
    new URL("../src/pages/Tenant.tsx", import.meta.url),
    "utf8",
  );
  const tenants = await readFile(
    new URL("../src/admin/Tenants.tsx", import.meta.url),
    "utf8",
  );
  for (const page of [shared, access, tenants])
    assert.match(page, /<ToolbarSearch\b/);
  const field = await readFile(
    new URL("../src/components/ToolbarSearch.tsx", import.meta.url),
    "utf8",
  );
  assert.match(field, /type="search"/);
  assert.match(field, /aria-label=\{placeholder\}/);
});

test("search inside the account and tenant panels keeps the focus ring on its wrapper", async () => {
  const styles = async (path) => readFile(new URL("../src/styles/" + path, import.meta.url), "utf8");
  const toolbar = await styles("shared/content.css");
  assert.match(toolbar, /\.search-field:focus-within\s*\{[^}]*box-shadow:/);
  for (const [sheet, container] of [["account.css", ".account-panel"], ["tenant-user.css", ".tenant-user-view"]]) {
    const css = await styles(sheet);
    assert.ok(css.includes(container + ' :is(input:not([type="search"]), button):focus-visible'));
    assert.ok(!css.includes(container + " :is(input, button):focus-visible"));
  }
});

test("tenant notices offer a themed refresh action only when retry is available", async () => {
  const { TenantNotice } = await server.ssrLoadModule("/src/components/TenantSwitcher.tsx");
  for (const c of Object.values(copy)) {
    const render = (onRetry) => renderToStaticMarkup(createElement(TenantNotice, {
      copy: c, kind: "service-unavailable", onRetry,
    }));
    const html = render(() => {});
    assert.match(html, /<button[^>]*class="secondary-button"/);
    assert.ok(html.includes(c.common.refresh));
    assert.doesNotMatch(render(undefined), /<button/);
  }
});

test("tenant and membership creation times use the platform time zone on both consoles", async () => {
  const { formatChinaDateTime } = await server.ssrLoadModule("/src/utils/time.ts");
  assert.equal(formatChinaDateTime("2026-01-31T16:05:07Z"), "2026-02-01 00:05:07");
  assert.equal(formatChinaDateTime(undefined), "—");
  for (const [file, fields] of [
    ["admin/Tenants.tsx", ["tenant.createdAt"]],
    ["admin/TenantDetail.tsx", ["tenant.createdAt", "member.createdAt ?? member.joinedAt"]],
    ["pages/Tenant.tsx", ["member.createdAt ?? member.joinedAt"]],
  ]) {
    const code = (await readFile(new URL("../src/" + file, import.meta.url), "utf8")).replace(/\s/g, "");
    for (const field of fields)
      assert.ok(code.includes("formatChinaDateTime(" + field.replace(/\s/g, "")), file + " " + field);
  }
});
