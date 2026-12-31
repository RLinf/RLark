import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

test("tenant filter distinguishes a read-only overview from a required tenant", async () => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false } });
  try {
    const { AdminTenantFilter } = await server.ssrLoadModule("/src/components/AdminTenantFilter.tsx");
    const render = (value, allTenants) => renderToStaticMarkup(createElement(AdminTenantFilter, {
      value, allTenants, zh: false, tenants: [{ id: "te-lab", displayName: "Robotics" }], onChange() {},
    }));
    assert.match(render("", true), /All tenants \(read-only\)/);
    assert.match(render("", false), /Select a tenant/);
    assert.match(render("te-lab", false), /Robotics/);
    assert.match(render("te-loading", true), /te-loading/);
  } finally { await server.close(); }
});

test("allocation uses an explicitly labelled full-width tenant picker", async () => {
  const server = await createServer({
    server: { middlewareMode: true, hmr: false },
  });
  try {
    const { AdminTenantFilter } = await server.ssrLoadModule(
      "/src/components/AdminTenantFilter.tsx",
    );
    const html = renderToStaticMarkup(
      createElement(AdminTenantFilter, {
        inForm: true,
        label: "Assign to tenant",
        zh: false,
        value: "",
        tenants: [],
        onChange() {},
      }),
    );
    assert.match(html, /class="admin-tenant-filter in-form"/);
    assert.match(html, /<label for="[^"]+-trigger">Assign to tenant<\/label>/);
    assert.match(html, /aria-haspopup="dialog"/);
    assert.match(html, /Select a tenant/);
    assert.doesNotMatch(html, /All tenants/);
  } finally {
    await server.close();
  }
});
