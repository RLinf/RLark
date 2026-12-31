import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { RegistryInfo } from "../dist/test/components/RegistryInfo.js";
import { clustersApi } from "../dist/test/backend.js";
import { AUTH_TENANT_KEY, TENANT_HEADER } from "../dist/test/api.js";

const page = readFileSync("src/pages/ImageRegistries.tsx", "utf8");
const admin = readFileSync("src/admin/AdminApp.tsx", "utf8");
const mock = readFileSync("src/mockBackend.ts", "utf8");
const backend = readFileSync("src/backend.ts", "utf8");

test("image registries use immutable IDs for routes and mutations", () => {
  assert.match(page, /key=\{item\.id\}/);
  assert.match(page, /onSelect\?\.\(item\.id\)/);
  assert.match(page, /imageRegistriesApi\.remove\(item\.id\)/);
  assert.match(backend, /image-registries\/\$\{encodeURIComponent\(id\)\}/);
  assert.match(admin, /selectedID=\{adminSub \|\| undefined\}/);
});

test("image registry forms submit explicit distribution scope", () => {
  assert.match(page, /"None" \| "Selected" \| "All"/);
  assert.match(page, /clusterSelection: \{ mode: "All", clusters: \[\] \}/);
  assert.match(page, /clusterSelection: form\.clusterSelection/);
  assert.match(page, /form\.password \? \{ password: form\.password \} : \{\}/);
});

test("registry cluster checkboxes stay in the form while storage uses a dropdown", () => {
  const css = readFileSync("src/styles/storage/create-dialog.css", "utf8");
  const storage = readFileSync("src/pages/Storage.tsx", "utf8");
  assert.match(
    page,
    /selection\.mode === "Selected" && \(\s*<div className="registry-cluster-options">/,
  );
  assert.doesNotMatch(page, /className="registry-cluster-select"/);
  assert.match(storage, /className="registry-cluster-select"/);
  const inline = css.match(/^\.registry-cluster-options\s*\{([^}]*)\}/m)?.[1];
  assert.ok(inline);
  assert.doesNotMatch(inline, /position:\s*(absolute|fixed)/);
  assert.match(
    css,
    /\.registry-cluster-select > \.registry-cluster-options\s*\{[^}]*position:\s*absolute/,
  );
});

test("mock backend implements ID-based image registry CRUD", () => {
  assert.match(mock, /path === "\/api\/v1\/image-registries"/);
  assert.match(mock, /item\.id === id/);
  assert.match(mock, /return json\(\{ ok: true \}, 202\)/);
});

test("operator registries are read-only and deployment targets use the agent client ID", () => {
  assert.match(admin, /<ImageRegistriesPage\s+canWrite=\{false\}/);
  assert.match(page, /canWrite: boolean/);
  assert.match(page, /onEdit=\{canWrite \?/);
  assert.match(page, /id: clientId, name: name \|\| clientId/);
});

const item = {
  tenantID: "team-a",
  name: "Training",
  registry: "registry.example.com",
  username: "reader",
  createdBy: "subject-1",
  createdByUsername: "creator",
  createdAt: "2026-12-03T08:00:00Z",
  clusterSelection: { mode: "All", clusters: [] },
};
const clusters = [
  { id: "east-1", name: "East" },
  { id: "west-1", name: "West" },
];

function details(props) {
  return renderToStaticMarkup(
    createElement(RegistryInfo, { item, zh: true, clusters, ...props }),
  );
}

test("both consoles show registry ownership, creation metadata and every available target", () => {
  const html = details({ tenantName: "Training Team" });
  for (const text of [
    "所属租户",
    "Training Team",
    "分发模式",
    "所有可用集群",
    "分发集群",
    "East",
    "West",
    "创建者",
    "creator",
    "创建时间",
    "2026-12-03 16:00:00",
    "已配置，不展示原文",
  ]) {
    assert.ok(html.includes(text), text);
  }
  assert.doesNotMatch(html, /subject-1/);
  assert.match(page, /<RegistryInfo/);
  assert.match(page, /item\.tenantID \|\| null/);
  assert.match(admin, /tenants=\{tenants\}/);
  assert.match(
    readFileSync("src/App.tsx", "utf8"),
    /tenants=\{tenant\.tenants\}/,
  );
});

test("selected clusters use client IDs and retain unresolved targets and legacy identity", () => {
  const html = details({
    zh: false,
    item: {
      ...item,
      createdByUsername: undefined,
      createdAt: undefined,
      clusterSelection: { mode: "Selected", clusters: ["east-1", "missing"] },
    },
  });
  assert.match(html, /Selected clusters/);
  assert.match(html, /East/);
  assert.match(html, /missing/);
  assert.doesNotMatch(html, /West/);
  assert.match(html, /team-a/);
  assert.match(html, /subject-1/);
  assert.match(html, /Created At<\/span><strong>—/);
});

test("stored-only, loading, unavailable and empty distribution scopes are distinct", () => {
  const stored = details({
    item: { ...item, clusterSelection: { mode: "None", clusters: [] } },
  });
  assert.match(stored, /不分发/);
  assert.doesNotMatch(stored, /East|West/);
  assert.match(details({ clusters: undefined }), /加载中/);
  assert.match(details({ clusters: null }), /暂时无法获取集群/);
  assert.match(details({ clusters: [] }), /暂无可用集群/);
});

test("cluster lookup scopes an admin detail to the owner without changing the active tenant", async (t) => {
  const previous = globalThis.sessionStorage;
  t.after(() => {
    globalThis.sessionStorage = previous;
  });
  globalThis.sessionStorage = {
    getItem: (key) => (key === AUTH_TENANT_KEY ? "active" : null),
  };
  const scopes = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(url, "/api/v1/clusters");
    scopes.push(init.headers.get(TENANT_HEADER));
    return Response.json({ data: [] });
  });
  await clustersApi.list(item.tenantID);
  await clustersApi.list();
  assert.deepEqual(scopes, ["team-a", "active"]);
});

import { registryCreateErrors } from "../dist/test/utils/registryValidation.js";

test("registry creation reports every missing field and clears corrected errors", () => {
  const draft = { ...item, password: " test value " };
  for (const zh of [true, false]) {
    for (const key of ["name", "registry", "username", "password"]) {
      for (const value of ["", " \t "]) {
        const errors = registryCreateErrors({ ...draft, [key]: value }, zh);
        assert.deepEqual(Object.keys(errors), [key]);
        assert.match(errors[key], zh ? /^请输入/ : /^Enter /);
      }
    }
    const selection = { mode: "Selected", clusters: [] };
    assert.deepEqual(
      Object.keys(
        registryCreateErrors(
          { ...draft, name: "", password: "", clusterSelection: selection },
          zh,
        ),
      ),
      ["name", "password", "clusterSelection"],
    );
    selection.clusters.push("east-1");
    assert.deepEqual(
      registryCreateErrors({ ...draft, clusterSelection: selection }, zh),
      {},
    );
    assert.deepEqual(registryCreateErrors(draft, zh), {});
    assert.equal(draft.password, " test value ");
  }
});
