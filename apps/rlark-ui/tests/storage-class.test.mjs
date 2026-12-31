import assert from "node:assert/strict";
import test from "node:test";

import { storageClassesApi, storageObjectsApi } from "../dist/test/backend.js";
import {
  filesPath,
  parseAdminRoute,
  parseRoute,
} from "../dist/test/utils/route.js";
import {
  normalizeStorageClass,
  resolveStorageClass,
} from "../dist/test/utils/storageClass.js";

const ids = [
  "sc-aaaaaaaaaaaaaaaa",
  "sc-bbbbbbbbbbbbbbbb",
  "sc-cccccccccccccccc",
];
const declarations = ids.map((storageClassName) => ({
  storageClassName,
  name: "shared",
}));

test("same-name declarations open distinct file lists in both consoles", async (t) => {
  globalThis.sessionStorage = { getItem: () => null };
  globalThis.window = { location: { pathname: "" } };
  t.after(() => {
    delete globalThis.sessionStorage;
    delete globalThis.window;
  });
  const root = "/api/v1/storage/storageclass";
  const data = Object.fromEntries(
    declarations.map((item) => [item.storageClassName, item]),
  );
  const requests = [];
  t.mock.method(globalThis, "fetch", async (path) => {
    if (path === root) return Response.json({ data });
    requests.push(path);
    return Response.json({ objects: [] });
  });

  const rows = Object.values(await storageClassesApi.list()).map(
    normalizeStorageClass,
  );
  assert.deepEqual(
    rows.map((row) => row.id),
    ids,
  );
  for (const row of rows) {
    assert.equal(row.name, "shared");
    assert.equal(resolveStorageClass(rows, row.id), row);
    window.location.pathname = filesPath(row.id);
    const tenant = parseRoute();
    const admin = parseAdminRoute(filesPath(row.id, true));
    assert.deepEqual(tenant, admin);
    await storageObjectsApi.list(tenant.sub, "");
  }
  assert.deepEqual(
    requests,
    ids.map((id) => `${root}/${id}/list?maxKeys=100`),
  );
});

test("detail links prefer an exact ID and never pick a name match arbitrarily", () => {
  const rows = declarations.map(normalizeStorageClass);
  assert.equal(resolveStorageClass(rows, "shared"), undefined);
  const legacy = normalizeStorageClass({ name: "shared" });
  assert.equal(resolveStorageClass([legacy, legacy], "shared"), undefined);
  assert.equal(resolveStorageClass([rows[0]], "shared"), rows[0]);
  const alias = normalizeStorageClass({
    name: ids[0],
    storageClassName: ids[1],
  });
  assert.equal(resolveStorageClass([alias, rows[0]], ids[0]), rows[0]);
});

test("the gateway ID wins over legacy IDs and names when present", () => {
  const legacy = { name: "shared", id: "old-id" };
  assert.equal(
    normalizeStorageClass({ ...legacy, storageClassName: ids[0] }).id,
    ids[0],
  );
  assert.equal(normalizeStorageClass(legacy).id, "old-id");
  assert.equal(normalizeStorageClass({ name: "unique" }).id, "unique");
});
