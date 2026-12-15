import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import {
  applyDefaultClusters,
  clusterNodeNamespaces,
  isClusterSchedulable,
  isDescriptionNodeLabel,
  isSchedulableClusterValue,
  lookupNodeLabel,
  matchNodeSelector,
  nodeCategories,
  nodeReportsObservedLabels,
  recoverSourceClusters,
  schedulableNodeNamespaces,
} from "../dist/test/utils/job.js";

const online = { id: "cluster-a", name: "cluster-a", phase: "Online" };
const downgraded = { id: "cluster-b", name: "cluster-b", phase: "Downgraded" };
const cordoned = { id: "gpu136", name: "gpu136", phase: "Cordoned" };
const offline = { id: "cluster-c", name: "cluster-c", phase: "Offline" };
const delisted = { id: "cluster-d", name: "cluster-d", phase: "Delisted" };

test("only Online and Downgraded clusters accept new placement", () => {
  assert.equal(isClusterSchedulable(online), true);
  assert.equal(isClusterSchedulable(downgraded), true);
  assert.equal(isClusterSchedulable(cordoned), false);
  assert.equal(isClusterSchedulable(offline), false);
  assert.equal(isClusterSchedulable(delisted), false);
});

test("nodes of stopped clusters are excluded from placement candidates", () => {
  const namespaces = schedulableNodeNamespaces([
    online,
    downgraded,
    cordoned,
    offline,
    delisted,
  ]);
  assert.deepEqual([...namespaces].sort(), ["cluster-a", "cluster-b"]);
});

test("placement candidates follow the cluster agent namespace", () => {
  const namespaces = schedulableNodeNamespaces([
    {
      id: "legacy",
      name: "legacy",
      agentNamespace: "workers-legacy",
      phase: "Online",
    },
  ]);
  assert.equal(namespaces.has("workers-legacy"), true);
  assert.equal(namespaces.has("legacy"), true);
});

test("a cloned job's stale or stopped cluster is not a valid target", () => {
  const schedulable = [online, downgraded];
  assert.equal(isSchedulableClusterValue("gpu136", schedulable), false);
  assert.equal(isSchedulableClusterValue("cluster-a", schedulable), true);
  assert.equal(isSchedulableClusterValue("cluster-b", schedulable), true);
  assert.equal(
    isSchedulableClusterValue("workers-legacy", [
      {
        id: "legacy",
        name: "legacy",
        agentNamespace: "workers-legacy",
        phase: "Online",
      },
    ]),
    true,
  );
  // A cluster outside the schedulable list must be rejected even when its
  // name matches an id alias.
  assert.equal(
    isSchedulableClusterValue("renamed", [
      { id: "renamed", name: "renamed", phase: "Cordoned" },
    ]),
    false,
  );
});

test("a cluster selection resolves every namespace alias", () => {
  const legacy = {
    id: "legacy",
    name: "legacy",
    agentNamespace: "workers-legacy",
    phase: "Online",
  };
  assert.deepEqual([...clusterNodeNamespaces("legacy", [legacy])].sort(), [
    "legacy",
    "workers-legacy",
  ]);
  assert.deepEqual(
    [...clusterNodeNamespaces("workers-legacy", [legacy])].sort(),
    ["legacy", "workers-legacy"],
  );
  assert.deepEqual([...clusterNodeNamespaces("unknown", [])], ["unknown"]);
});

test("CreateJob validates and renders only schedulable placement targets", async () => {
  const source = await readFile(
    new URL("../src/pages/CreateJob.tsx", import.meta.url),
    "utf8",
  );
  assert.match(source, /schedulableNodeNamespaces\(list\)/);
  assert.match(source, /nodes=\{placementNodes\}/);
  assert.match(
    source,
    /!isSchedulableClusterValue\(resource\.cluster, availableClusters\)/,
  );
  assert.match(source, /selectedNames\.length > selectedNodes\.length/);
  assert.match(source, /matchedNodes\.length === 0/);
  // 复制/编辑任务的集群是用户的显式选择，只能补空值，不能被静默改写成列表首项。
  assert.match(source, /resolveRoleCluster\(/);
  // 不可用角色从当前状态派生，且只在恢复结束后判定，避免恢复前把空值当成失效。
  assert.match(source, /const unavailableRoles = useMemo\(/);
  assert.match(source, /unavailableRoles\.includes\(role\)/);
  // 恢复与补默认值各自是一个阶段，组件必须按顺序调用。
  assert.match(source, /recoverSourceClusters\(/);
  assert.match(source, /applyDefaultClusters\(/);
  // 默认集群必须等源任务恢复结束，否则默认值会先占住空位，反查再也没有机会。
  assert.match(
    source,
    /if \(recoveryDone \|\| !clustersLoaded \|\| nodesLoading\) return/,
  );
  assert.match(
    source,
    /if \(!recoveryDone \|\| availableClusters\.length === 0\) return/,
  );
  // 节点裁剪同样要等恢复结束，否则会先删掉原任务在待恢复集群上的节点。
  // 条件可能被格式化工具折行，因此只约束各项的顺序与内容。
  assert.match(
    source,
    /!recoveryDone \|\|\s*!clustersLoaded \|\|\s*nodesLoading \|\|\s*allNodes\.length === 0/,
  );
  // 新任务没有源角色，直接进入可补默认值的状态，不必等一次空的恢复。
  assert.match(source, /sourceRoleIdsRef\.current\.size === 0/);
});

function roleResource(role, cluster, nodeSelector) {
  return {
    role,
    cluster,
    nodeSelector,
    replicas: 1,
    cpu: "1",
    memory: "1Gi",
    gpu: "",
    devices: [],
    image: "rlark:latest",
    prepareScript: "",
    envs: [],
    mounts: [],
  };
}

const clusterA = { id: "cluster-a", name: "cluster-a", phase: "Online" };
const clusterB = { id: "cluster-b", name: "cluster-b", phase: "Online" };
const nodeInB = {
  metadata: { name: "worker-b-0", namespace: "cluster-b" },
  status: { observedNodeLabels: { "kubernetes.io/hostname": "worker-b-0" } },
};

test("source cluster recovery is not preempted by the default cluster", () => {
  const sourceRoleIds = new Set(["Actor"]);
  const draft = {
    Actor: roleResource("Actor", "", "kubernetes.io/hostname=worker-b-0"),
  };

  // 顺序反了：默认值先执行会把空集群填成 A，反查再也不会恢复 B。
  const defaulted = applyDefaultClusters(draft, "cluster-a");
  assert.equal(defaulted.Actor.cluster, "cluster-a");
  const lateRecovery = recoverSourceClusters(
    defaulted,
    sourceRoleIds,
    [nodeInB],
    [clusterA, clusterB],
  );
  assert.equal(lateRecovery.Actor.cluster, "cluster-a");

  // 正确顺序：先恢复，再补默认值。
  const recovered = recoverSourceClusters(
    draft,
    sourceRoleIds,
    [nodeInB],
    [clusterA, clusterB],
  );
  assert.equal(recovered.Actor.cluster, "cluster-b");
  const completed = applyDefaultClusters(recovered, "cluster-a");
  assert.equal(completed.Actor.cluster, "cluster-b");
});

test("source cluster recovery keeps values it cannot determine", () => {
  const sourceRoleIds = new Set(["Actor", "Env"]);
  const draft = {
    // 选择器同时命中两个集群，不能取首项。
    Actor: roleResource("Actor", "", "rlark.io/city=shenzhen"),
    // 新任务角色不属于源任务，交给默认值。
    Env: roleResource("Env", "", "kubernetes.io/hostname=worker-b-0"),
    // 已有显式选择时恢复不得覆盖。
    Rollout: roleResource("Rollout", "cluster-b", ""),
  };
  const nodes = [
    nodeInB,
    {
      metadata: { name: "worker-a-0", namespace: "cluster-a" },
      status: {
        observedNodeLabels: {
          "kubernetes.io/hostname": "worker-a-0",
          "rlark.io/city": "shenzhen",
        },
      },
    },
    {
      metadata: { name: "worker-b-1", namespace: "cluster-b" },
      status: {
        observedNodeLabels: {
          "kubernetes.io/hostname": "worker-b-1",
          "rlark.io/city": "shenzhen",
        },
      },
    },
  ];

  const recovered = recoverSourceClusters(draft, new Set(["Actor"]), nodes, [
    clusterA,
    clusterB,
  ]);
  assert.equal(recovered.Actor.cluster, "");
  assert.equal(recovered.Rollout.cluster, "cluster-b");

  // 恢复只处理源任务角色：Env 不在源角色集合里，保持空值等默认值。
  const withEnvSource = recoverSourceClusters(
    draft,
    new Set(["Env"]),
    [nodeInB],
    [clusterA, clusterB],
  );
  assert.equal(withEnvSource.Env.cluster, "cluster-b");
  assert.equal(withEnvSource.Actor.cluster, "");

  const completed = applyDefaultClusters(withEnvSource, "cluster-a");
  assert.equal(completed.Actor.cluster, "cluster-a");
  // 已恢复的 B 不会被默认值改写。
  assert.equal(completed.Env.cluster, "cluster-b");
});

test("node label lookup follows the Gateway fallback order", () => {
  const node = {
    metadata: {
      annotations: { "rlark.io/city": "shenzhen" },
      labels: { "rlark.io/region": "south", "rlark.io/model": "A100" },
    },
    status: {
      observedNodeLabels: {
        "rlark.io/region": "north",
        "kubernetes.io/hostname": "node-1",
      },
    },
  };
  assert.deepEqual(lookupNodeLabel(node, "rlark.io/city"), {
    value: "shenzhen",
    origin: "annotations",
  });
  // 描述类标签先看 annotations，再看 labels，最后才看上报值。
  assert.deepEqual(lookupNodeLabel(node, "rlark.io/region"), {
    value: "south",
    origin: "labels",
  });
  // 非描述类标签只认数据面上报的值。
  assert.deepEqual(lookupNodeLabel(node, "kubernetes.io/hostname"), {
    value: "node-1",
    origin: "observed",
  });
  assert.equal(lookupNodeLabel(node, "rlark.io/node-category"), undefined);
  // gpu-model / device-model 缺省时回退到通用的 model 描述。
  assert.deepEqual(lookupNodeLabel(node, "rlark.io/gpu-model"), {
    value: "A100",
    origin: "labels",
  });
  assert.equal(isDescriptionNodeLabel("rlark.io/node-category-edge"), true);
  assert.equal(isDescriptionNodeLabel("kubernetes.io/hostname"), false);
});

test("node selectors distinguish unreported labels from mismatched values", () => {
  const reported = {
    status: { observedNodeLabels: { "kubernetes.io/hostname": "node-1" } },
  };
  const trimmed = {
    status: { observedNodeLabels: { "rlark.io/city": "shenzhen" } },
  };
  assert.equal(nodeReportsObservedLabels(reported), true);
  assert.equal(nodeReportsObservedLabels({ status: {} }), false);

  assert.equal(
    matchNodeSelector(reported, { "kubernetes.io/hostname": "node-1" }),
    "matched",
  );
  assert.equal(
    matchNodeSelector(reported, { "kubernetes.io/hostname": "node-2" }),
    "mismatched",
  );
  // 已上报标签但缺少该键，等同 Gateway 的 false，属于不匹配。
  assert.equal(
    matchNodeSelector(reported, { "rlark.io/city": "shenzhen" }),
    "mismatched",
  );
  // 描述类键不需要原生标签，节点未上报也仍是确定的不匹配。
  assert.equal(
    matchNodeSelector({ status: {} }, { "rlark.io/city": "sz" }),
    "mismatched",
  );
  // 只有选择器真的依赖原生标签、节点又从未上报时，才算无法判定。
  assert.equal(
    matchNodeSelector({ status: {} }, { "kubernetes.io/hostname": "node-1" }),
    "unreported",
  );
  // 逗号分隔的候选值等价于标签选择器的 in 语义。
  assert.equal(
    matchNodeSelector(trimmed, { "rlark.io/city": "beijing, shenzhen" }),
    "matched",
  );
  // 单个空值是有意义的匹配值，Gateway 只匹配标签值为空的节点。
  assert.equal(
    matchNodeSelector(
      { metadata: { annotations: { "rlark.io/city": "" } }, status: {} },
      { "rlark.io/city": "" },
    ),
    "matched",
  );
  assert.equal(
    matchNodeSelector({ status: {} }, { "rlark.io/city": "" }),
    "mismatched",
  );
  // 多值集合里包含空项属于无效选择器，按不匹配处理而不是忽略该条件。
  assert.equal(
    matchNodeSelector(trimmed, { "rlark.io/city": "shenzhen," }),
    "mismatched",
  );
  // 纯描述键选择器在节点未上报时仍可判定，不能归入 unreported。
  assert.equal(
    matchNodeSelector({ status: {} }, { "rlark.io/region": "south" }),
    "mismatched",
  );
});

test("node categories follow the Gateway normalization rules", () => {
  // 规范注解里的分类布尔键优先于 legacy 标签。
  const annotated = {
    metadata: {
      annotations: { "rlark.io/node-category-cloud": "true" },
      labels: { "rlark.io/node-category": "edge" },
    },
    status: {},
  };
  assert.deepEqual(nodeCategories(annotated), ["cloud"]);
  assert.equal(
    matchNodeSelector(annotated, { "rlark.io/node-category": "cloud" }),
    "matched",
  );
  assert.equal(
    matchNodeSelector(annotated, { "rlark.io/node-category": "edge" }),
    "mismatched",
  );
  // 布尔分类键取反时，选择器值集合决定是否匹配。
  assert.equal(
    matchNodeSelector(annotated, { "rlark.io/node-category-edge": "false" }),
    "matched",
  );
  assert.equal(
    matchNodeSelector(annotated, { "rlark.io/node-category-edge": "true" }),
    "mismatched",
  );

  // 没有规范注解时，按 annotations → labels → 上报值取第一个带分类键的 map。
  const legacyInLabels = {
    metadata: { labels: { "rlark.io/node-category": "edge, robot" } },
    status: { observedNodeLabels: { "rlark.io/node-category": "cloud" } },
  };
  assert.deepEqual(nodeCategories(legacyInLabels), ["edge", "robot"]);
  assert.equal(
    matchNodeSelector(legacyInLabels, { "rlark.io/node-category": "edge" }),
    "matched",
  );
  assert.equal(
    matchNodeSelector(legacyInLabels, { "rlark.io/node-category": "cloud" }),
    "mismatched",
  );

  const observedOnly = {
    status: { observedNodeLabels: { "rlark.io/node-category-robot": "true" } },
  };
  assert.deepEqual(nodeCategories(observedOnly), ["robot"]);
  assert.deepEqual(nodeCategories({ status: {} }), []);
  // 畸形分类值会让 Gateway 报错，界面按不匹配处理而不是假装匹配。
  assert.equal(
    nodeCategories({
      metadata: { annotations: { "rlark.io/node-category-edge": "yes" } },
      status: {},
    }),
    undefined,
  );
  assert.equal(
    matchNodeSelector(
      {
        metadata: { labels: { "rlark.io/node-category": "datacenter" } },
        status: {},
      },
      { "rlark.io/node-category": "datacenter" },
    ),
    "mismatched",
  );
});

test("cloned or restarted drafts drop nodes that are no longer schedulable", async () => {
  const source = await readFile(
    new URL("../src/pages/CreateJob.tsx", import.meta.url),
    "utf8",
  );
  // 复制或编辑后重启时，源任务选择的节点可能已不可用或不属于当前集群。
  // 表单数据必须移除这些节点，提交内容和 YAML 预览才不会继续引用它们。
  assert.match(source, /nodeAvailabilityState\(node\)\.kind !== "unavailable"/);
  assert.match(
    source,
    /const keptNames = hostnames\.filter\(\(name\) => selectableNames\.has\(name\)\)/,
  );
  assert.match(source, /nodeSelector: selectorToStr\(selector\)/);
  assert.match(source, /replicas: keptNames\.length/);
  assert.match(source, /delete selector\["kubernetes\.io\/hostname"\]/);
});
