import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

test("only fully successful node operations are removed from a batch selection", async () => {
  const { successfulNodeNames } = await import("../dist/test/utils/nodeBatchMetadata.js");
  const results = [{ name: "partial", error: "busy" }, { name: "ok" }, { name: "partial" }, { name: "failed", error: "" }];
  assert.deepEqual([...successfulNodeNames(results)], ["ok"]);
  assert.deepEqual([...successfulNodeNames([])], []);
});

test("allocation filters only match known states and reset to the full node list", async () => {
  const { matchesAllocationFilter } = await import("../dist/test/utils/tenant.js");
  const states = [true, false, undefined];
  const matches = (filter) => states.filter((assigned) => matchesAllocationFilter(filter, assigned));
  assert.deepEqual(matches(["assigned"]), [true]);
  assert.deepEqual(matches(["unassigned"]), [false]);
  assert.deepEqual(matches(["assigned", "unassigned"]), [true, false]);
  assert.deepEqual(matches([]), states);
});

test("operator tables place allocation after availability and batch actions below selected rows", async () => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false } });
  try {
    const { NodeResourceBrowser } = await server.ssrLoadModule("/src/components/NodeResourceBrowser.tsx");
    const { copy } = await server.ssrLoadModule("/src/i18n.ts");
    const nodes = ["a", "b"].map(name => ({ metadata: { name, namespace: "lab" }, spec: {}, status: {} }));
    for (const compact of [false, true]) {
      const render = keys => renderToStaticMarkup(createElement(NodeResourceBrowser, {
        nodeWorkloads: {
          "lab/a": { jobs: ["job-one", "job-two"], workers: 3 },
          "other/a": { jobs: ["other-cluster"], workers: 1 },
        },
        nodes, copy: copy.en, selectedNodeKeys: new Set(keys), onSelectionChange() {},
        onSelectNode() {}, onToggleScheduling() {}, onUnmanageNode() {}, compact,
      }));
      assert.doesNotMatch(render([]), /Batch assign/);
      assert.doesNotMatch(render(["lab/a"]), /Batch assign/);
      const html = render(["lab/a","lab/b"]);
      assert.match(html, /<button[^>]*class="col-filter-button[^"]*"[^>]*aria-label="Allocation"/);
      assert.match(html, /Availability[\s\S]*?>Allocation<[\s\S]*?Resources[\s\S]*?>Task Count<[\s\S]*?>Actions</);
      assert.match(html, /class="node-row-task" title="job-one, job-two"><i[^>]*><\/i>2<\/span><div class="node-scheduling-actions"/);
      assert.doesNotMatch(html, /other-cluster/);
      assert.equal(html.match(/class="node-row-task"/g)?.length, nodes.length);
      assert.match(html, /node-detail-link[\s\S]*?node-scheduling-actions[\s\S]*?node-allocation-batch-bar[\s\S]*?Batch assign/);
    }
    const user = renderToStaticMarkup(createElement(NodeResourceBrowser, {nodes, copy: copy.en, onSelectNode() {}}));
    assert.doesNotMatch(user, /Batch assign|node-table-actions-head|>Allocation</);
  } finally { await server.close(); }
});

test("node details distinguish the allocation action from compact table actions", async () => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false } });
  try {
    const { NodeAllocationActions, NodeDetailAllocation } = await server.ssrLoadModule("/src/admin/NodeAllocation.tsx");
    const node = {metadata: {name: "node-a"}, spec: {}, status: {}};
    const opening = renderToStaticMarkup(createElement(NodeDetailAllocation, {node, zh: true}));
    assert.match(opening, /分配状态/);
    assert.match(opening, /role="status"/);
    assert.doesNotMatch(opening, /<button|未分配/);

    const state = {loading: false, error: "", allocations: [], tenants: []};
    const render = (detail) => renderToStaticMarkup(createElement(NodeAllocationActions, {nodes: [node], zh: true, state, detail}));
    assert.match(render(true), /class="primary-button"[^>]*>分配节点</);
    state.allocations.push({tenant: {id: "team"}, binding: {id: "binding", resourceName: "node-a"}});
    assert.match(render(true), /class="secondary-button"[^>]*>回收节点</);
    assert.match(render(false), /class="plain-button"[^>]*>回收</);
  } finally { await server.close(); }
});
