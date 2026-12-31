import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import {
  nodeInventorySummary,
  isValidAgentID,
  isNodeOnlyCluster,
  supportsServiceAccess,
  clusterManagementLabel,
  clusterAccessLabel,
  clusterAccessReasonDetail,
} from "../dist/test/utils/clusterManagement.js";
import { isClusterSchedulable } from "../dist/test/utils/job.js";

test("missing management mode is unified Kubernetes, regardless of runtime or legacy inference", () => {
  assert.equal(
    isNodeOnlyCluster({ nodeServiceOnly: true, type: "Docker" }),
    false,
  );
  assert.equal(clusterManagementLabel({}, true), "集群统一接入");
  assert.equal(
    isNodeOnlyCluster({ managementMode: "NodeOnly", totalNodes: 0 }),
    true,
  );
  assert.equal(
    clusterManagementLabel({ managementMode: "NodeOnly" }, true),
    "主机逐台接入",
  );
});

test("service access requires unified management, including legacy and offline Kubernetes clusters", () => {
  assert.equal(supportsServiceAccess({}), true);
  assert.equal(
    supportsServiceAccess({ managementMode: "ClusterAgent", phase: "Offline" }),
    true,
  );
  assert.equal(
    supportsServiceAccess({ managementMode: "NodeOnly", totalNodes: 0 }),
    false,
  );
  assert.equal(supportsServiceAccess({ managementMode: "Unknown" }), false);
});

test("access health and empty clusters have explicit labels", () => {
  assert.equal(
    isClusterSchedulable({ managementMode: "NodeOnly", phase: "Online" }),
    false,
  );
  assert.equal(isClusterSchedulable({ phase: "Online" }), true);
  assert.equal(clusterAccessLabel({ accessStatus: "True" }, true), "接入正常");
  assert.equal(
    clusterAccessLabel(
      { accessStatus: "False", accessReason: "NodeServicesDegraded" },
      true,
    ),
    "接入降级",
  );
  assert.equal(
    clusterAccessLabel({ accessReason: "NoNodesRegistered" }, true),
    "暂无节点",
  );
  assert.equal(clusterAccessLabel({}, false), "Access unknown");
  assert.equal(
    clusterAccessReasonDetail(
      { accessStatus: "True", accessReason: "NodesHealthy" },
      true,
    ),
    "",
  );
  assert.equal(
    clusterAccessReasonDetail(
      { accessStatus: "False", accessReason: "NoNodesRegistered" },
      true,
    ),
    "",
  );
  assert.equal(
    clusterAccessReasonDetail(
      { accessStatus: "False", accessReason: "NodeServicesDegraded" },
      true,
    ),
    "",
  );
  assert.equal(
    clusterAccessReasonDetail(
      { accessStatus: "Unknown", accessReason: "AgentScopeConflict" },
      true,
    ),
    "原因：AgentScopeConflict",
  );
});

test("node-only creation uses scoped provisioning, not broad Agent credentials or a manifest", () => {
  const source = readFileSync(
    new URL("../src/admin/CreateCluster.tsx", import.meta.url),
    "utf8",
  );
  assert.match(source, /clustersApi\.create\(id, mode\)/);
  assert.match(source, /if \(initialClusterID\)\s+setCredential/);
  assert.match(source, /if \(!initialClusterID\) return/);
  assert.match(source, /mode === "NodeOnly"/);
  assert.match(source, /Cluster created; no nodes yet/);
  assert.doesNotMatch(source, /tenant_id|tenantId|localStorage|sessionStorage/);
});

test("both cluster creation modes and explicit signing validate the ID before requests", () => {
  const source = readFileSync(
    new URL("../src/admin/CreateCluster.tsx", import.meta.url),
    "utf8",
  );
  const handler = source.slice(
    source.indexOf("const submit ="),
    source.indexOf("  return (", source.indexOf("const submit =")),
  );
  const validation = handler.indexOf("validClusterID(id)");
  assert.ok(
    validation >= 0 &&
      validation < handler.indexOf("clustersApi.create(id, mode)") &&
      validation < handler.indexOf("certificatesApi.sign(id, scope)"),
  );
  assert.match(handler, /const id = clusterID\.trim\(\)/);
  assert.match(handler, /certificatesApi\.sign\(id, scope\)/);
  assert.doesNotMatch(handler, /toLowerCase/);
});

test("Agent IDs use the same lowercase DNS-label grammar and namespace length budget", () => {
  for (const id of ["a", "0", "shanghai-gb300", "a".repeat(57)]) {
    assert.equal(isValidAgentID(id), true, id);
  }
  for (const id of [
    "",
    " ",
    "GB300",
    "TEST",
    "a.b",
    "a_b",
    "-a",
    "a-",
    " a",
    "a ",
    "a b",
    "a\n",
    "a".repeat(58),
  ]) {
    assert.equal(isValidAgentID(id), false, JSON.stringify(id));
  }
  assert.equal(isValidAgentID(" lab ".trim()), true);
  assert.equal(isValidAgentID(" GB300 ".trim()), false);
});

test("inventory separates empty results from unavailable data and hides upstream errors", () => {
  assert.equal(nodeInventorySummary({}, true), "0 未纳管 · 0 已纳管");
  assert.equal(nodeInventorySummary({ nodes: [{ managed: true }] }, false), "0 unmanaged · 1 managed");
  const data = { nodes: [{ managed: false }], error: "private proxy detail" };
  for (const zh of [true, false]) {
    const summary = nodeInventorySummary(data, zh);
    assert.equal(summary, nodeInventorySummary(null, zh));
    assert.match(summary, /Agent/);
    assert.doesNotMatch(summary, /private proxy detail/);
  }
  assert.equal(nodeInventorySummary({ nodes: data.nodes }, true), "1 未纳管 · 0 已纳管");
});
