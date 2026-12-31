import assert from "node:assert/strict";
import test from "node:test";

import {
  filesPath,
  hasTerminalSession,
  isAdminPath,
  parseAdminRoute,
  parseRoute,
} from "../dist/test/utils/route.js";

test("admin routes preserve the storage class file browser context", () => {
  assert.equal(filesPath("shared/data"), "/files/shared%2Fdata");
  assert.equal(filesPath("shared/data", true), "/admin/files/shared%2Fdata");
  assert.deepEqual(parseAdminRoute("/admin/files/shared%2Fdata"), {
    page: "files",
    sub: "shared/data",
  });
});

test("admin path matching observes a route boundary", () => {
  assert.equal(isAdminPath("/admin"), true);
  assert.equal(isAdminPath("/admin/jobs"), true);
  assert.equal(isAdminPath("/administrator"), false);
});

test("terminal requires an access token", () => {
  const storage = (values) => ({ getItem: (key) => values[key] ?? null });
  assert.equal(
    hasTerminalSession(storage({ "rlark-auth-token": "token" })),
    true,
  );
  assert.equal(hasTerminalSession(storage({ "rlark-user-auth": "1" })), false);
  assert.equal(hasTerminalSession(storage({})), false);
});

test("creation belongs to cluster management without claiming a valid cluster ID", () => {
  assert.deepEqual(parseAdminRoute("/admin/create-cluster"), {
    page: "clusters-list",
    sub: "_create",
  });
  assert.deepEqual(parseAdminRoute("/admin/clusters-list/_create"), {
    page: "clusters-list",
    sub: "_create",
  });
  assert.deepEqual(parseAdminRoute("/admin/clusters-list/create"), {
    page: "clusters-list",
    sub: "create",
  });
});

test("user navigation and saved tenant links resolve to the same sections", () => {
  for (const [current, legacy, sub] of [
    ["/users", "/tenant", "account"],
    ["/users/access", "/tenant-members", "access"],
    ["/users/account", "/account", "account"],
  ]) {
    assert.deepEqual(parseRoute(current), { page: "users", sub });
    assert.deepEqual(parseRoute(legacy + "/"), parseRoute(current));
  }
  assert.deepEqual(parseRoute("/tenant-settings"), { page: "users", sub: "account" });
  assert.deepEqual(parseAdminRoute("/admin/tenants"), { page: "tenants", sub: "" });
});
