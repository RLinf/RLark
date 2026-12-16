import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import {
  isValidAgentID,
  isNodeOnlyCluster,
  clusterManagementLabel,
  clusterAccessLabel,
} from "../dist/test/utils/clusterManagement.js";
import { isClusterSchedulable } from "../dist/test/utils/job.js";

test("missing management mode is unified Kubernetes, regardless of runtime or legacy inference", () => {
  assert.equal(
    isNodeOnlyCluster({ nodeServiceOnly: true, type: "Docker" }),
    false,
  );
  assert.equal(clusterManagementLabel({}, true), "统一管理");
  assert.equal(
    isNodeOnlyCluster({ managementMode: "NodeOnly", totalNodes: 0 }),
    true,
  );
  assert.equal(
    clusterManagementLabel({ managementMode: "NodeOnly" }, true),
    "分散节点",
  );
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
});

test("node-only creation produces configuration, not broad Agent credentials or deployment", () => {
  const source = readFileSync(
    new URL("../src/admin/CreateCluster.tsx", import.meta.url),
    "utf8",
  );
  assert.match(source, /managementMode: "NodeOnly"/);
  assert.match(source, /not created yet/);
  assert.match(source, /Dedicated node-service certificate per node/);
});

test("both cluster creation modes validate the ID before signing or generating YAML", () => {
  const source = readFileSync(
    new URL("../src/admin/CreateCluster.tsx", import.meta.url),
    "utf8",
  );
  const handler = source.slice(
    source.indexOf("const handleSign ="),
    source.indexOf("const deployYaml ="),
  );
  const validation = handler.indexOf("isValidAgentID(id)");
  assert.ok(
    validation >= 0 &&
      validation < handler.indexOf('managementMode === "NodeOnly"'),
  );
  assert.match(handler, /const id = clusterId\.trim\(\)/);
  assert.match(handler, /certificatesApi\.sign\(id\)/);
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
