import assert from "node:assert/strict";
import { after, before, test } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

let server, AccountPage, copy;
before(async () => {
  server = await createServer({ server: { middlewareMode: true, hmr: false } });
  ({ AccountPage } = await server.ssrLoadModule("/src/pages/Account.tsx"));
  ({ copy } = await server.ssrLoadModule("/src/i18n.ts"));
});
after(() => server?.close());

const props = {
  tenantID: "te-active",
  me: { id: "u-person", username: "Example", defaultTenantId: "te-default" },
  tenants: [
    { id: "te-active", displayName: "ActiveTenant" },
    { id: "te-default", displayName: "DefaultTenant" },
  ],
  onChanged() {},
};
const render = (overrides) =>
  renderToStaticMarkup(createElement(AccountPage, { copy: copy.en, ...props, ...overrides }));

test("account details identify each copy action and show only this sign-in’s tenant", () => {
  const html = render();
  for (const label of ["User ID", "Tenant ID", "Sign-in account"]) {
    assert.ok(html.includes(`aria-label="Copy · ${label}"`));
  }
  assert.match(html, /Example@ActiveTenant/);
  assert.ok(html.includes(copy.en.account.tenantInfo));
  assert.ok(!html.includes("DefaultTenant"));
  assert.ok(!html.includes(copy.en.account.setDefault));
});

test("the built-in tenant uses its canonical sign-in suffix while keeping its display name", () => {
  const html = render({
    tenantID: "default",
    tenants: [{ id: "default", displayName: "Default" }],
    me: { id: "u-user", username: "user" },
  });
  assert.match(html, /<code>user@default<\/code>/);
  assert.match(html, /<span>Default<\/span>/);
});

test("a cooling-down username is read-only with an explanation beside it", () => {
  const html = render({ me: { ...props.me, usernameChangedAt: new Date().toISOString() } });
  assert.match(html, /<button[^>]*disabled=""[^>]*>Edit username<\/button>/);
  assert.ok(html.includes(copy.en.account.renameCooldown));
});

test("the first-login screen exposes only the labelled password form", () => {
  const html = render({ passwordOnly: true });
  assert.equal([...html.matchAll(/type="password"/g)].length, 3);
  assert.match(html, /autoComplete="current-password"/i);
  assert.ok(html.includes(copy.en.account.firstPasswordHint));
  assert.ok(!html.includes("Example"));
  assert.ok(!html.includes("account-tenants-title"));
  assert.ok(!html.includes("account-profile-title"));
});

test("the profile offers a password dialog from sign-in information and keeps credential fields out of the page", () => {
  const html = render();
  assert.ok(html.includes(copy.en.account.loginInfo));
  assert.match(html, /aria-haspopup="dialog"[^>]*>Change password</);
  assert.ok(!html.includes('type="password"'));
});
