import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { createRequire } from "node:module";
import { runInNewContext } from "node:vm";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
import { getGPUResourceKey } from "../dist/test/utils/nodeResources.js";
import { managementValue } from "../dist/test/utils/nodeMetadata.js";
import * as nodeState from "../dist/test/utils/nodeState.js";
import { nodeAvailabilityState } from "../dist/test/utils/nodeState.js";
import { availableResource } from "../dist/test/utils/resourceAvailability.js";
import { parseNodeSelectorStr, selectorToStr } from "../dist/test/utils/job.js";
import { generateJobCRD } from "../dist/test/utils/job.js";
import { crdToJob } from "../dist/test/utils/crd.js";

const pickerSource = await readFile(
  new URL("../src/components/ResourcePlacementPicker.tsx", import.meta.url),
  "utf8",
);

test("lists nodes without discovered device resources", () => {
  assert.match(pickerSource, /if \(resources\.length === 0\)/);
  assert.match(pickerSource, /model: "__undiscovered_device__"/);
  assert.match(pickerSource, /resourceKey: ""/);
  assert.match(pickerSource, /"未分类"/);
  assert.match(pickerSource, /"未发现设备"/);
});

const pickerAST = ts.createSourceFile(
  "ResourcePlacementPicker.tsx", pickerSource, ts.ScriptTarget.Latest, true,
  ts.ScriptKind.TSX,
);
function findNode(predicate) {
  let found;
  function visit(node) {
    if (found) return;
    if (predicate(node)) found = node;
    else ts.forEachChild(node, visit);
  }
  visit(pickerAST);
  assert.ok(found);
  return found;
}
function initializer(name) {
  return findNode(node => ts.isVariableDeclaration(node) &&
    node.name.getText(pickerAST) === name).initializer;
}
function evaluate(expression, scope = {}) {
  const code = ts.transpileModule(`const value = (${expression.getText(pickerAST)});`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022 },
  }).outputText;
  return new Function(...Object.keys(scope), `${code}\nreturn value;`)(...Object.values(scope));
}
const isAvailable = evaluate(initializer("isAvailable"), { nodeAvailabilityState });
const nodeResources = evaluate(
  findNode(node => ts.isFunctionDeclaration(node) && node.name?.text === "nodeResources"),
  {
    quantity: evaluate(initializer("quantity")), availableResource, getGPUResourceKey,
    getNodeGPUModel: node => managementValue(node, "rlark.io/gpu-model"),
    UNLABELED_GPU: "__unlabeled_gpu__",
  },
);
const makeNode = (name, capacity, model = "", used = {}) => ({
  metadata: { name, namespace: "cluster-a", annotations: { "rlark.io/device-model": model } },
  status: { capacity, allocatable: capacity, used,
    conditions: [{ type: "Schedulable", status: "True" }] },
});
function optionsFor(nodes, reclaimable = {}) {
  const resources = nodes.flatMap(node => nodeResources(node, reclaimable));
  return evaluate(initializer("resourceOptions").arguments[0], { resources, isAvailable })();
}

test("a device resource without model metadata keeps its real capacity and request key", () => {
  const a = makeNode("a", { "rlinf.io/device": "1" });
  delete a.metadata.annotations;
  const [option] = optionsFor([a]);
  assert.equal(option.id, "device:rlinf.io/device");
  assert.equal(option.freeDevices, 1);
  assert.equal(option.totalDevices, 1);
  assert.equal(option.availableNodes, 1);
  assert.equal(option.totalNodes, 1);
  assert.equal(option.resources[0].configured, true);
  assert.equal(option.resources[0].resourceKey, "rlinf.io/device");
  assert.doesNotMatch(pickerSource, /getNodeDeviceModel|__unset_device_model__|未设置设备型号/);
});

test("device pools group by resource key regardless of device model metadata", () => {
  const options = optionsFor([
    makeNode("a", { "rlinf.io/device": "1" }, "franka"),
    makeNode("b", { "rlinf.io/device": "1" }, "unitree"),
  ]);
  assert.equal(options.length, 1);
  assert.equal(options[0].totalDevices, 2);
  assert.equal(options[0].freeDevices, 2);
  assert.equal(options[0].totalNodes, 2);
  assert.equal(options[0].availableNodes, 2);
});

test("distinct device resources stay separate even with the same model or node", () => {
  const options = optionsFor([
    makeNode("a", { "rlinf.io/device-franka": "1", "rlinf.io/device": "1" }, "same-model"),
    makeNode("b", { "rlinf.io/device-unitree": "2" }, "same-model"),
  ]);
  assert.deepEqual(options.map(option => option.id).sort(), [
    "device:rlinf.io/device", "device:rlinf.io/device-franka", "device:rlinf.io/device-unitree",
  ]);
  for (const option of options) {
    assert.equal(option.totalNodes, 1);
    assert.ok(option.resources.every(resource => `device:${resource.resourceKey}` === option.id));
  }
});

test("device statistics account for usage, reclaimable resources and unavailable nodes", () => {
  const a = makeNode("a", { "rlinf.io/device": "1" }, "", { "rlinf.io/device": "1" });
  const b = makeNode("b", { "rlinf.io/device": "1" });
  b.status.conditions[0].status = "False";
  let [option] = optionsFor([a, b]);
  assert.equal(option.totalDevices, 2);
  assert.equal(option.freeDevices, 0);
  assert.equal(option.totalNodes, 2);
  assert.equal(option.availableNodes, 0);
  [option] = optionsFor([a, b], { "cluster-a/a": { "rlinf.io/device": 1 } });
  assert.equal(option.freeDevices, 1);
  assert.equal(option.availableNodes, 1);
});

test("device discovery handles allocatable-only resources and excludes zero or unrelated resources", () => {
  const a = makeNode("a", { "rlinf.io/device-zero": "0", "example.com/other": "4" });
  a.status.allocatable = { ...a.status.capacity, "rlinf.io/device": "1" };
  const [resource] = nodeResources(a, {});
  assert.equal(resource.resourceKey, "rlinf.io/device");
  assert.equal(resource.total, 1);
  assert.equal(resource.free, 1);
  delete a.status.capacity;
  assert.equal(nodeResources(a, {}).length, 1);
  const [missing] = nodeResources(makeNode("missing", {}, "franka"), {});
  assert.equal(missing.model, "__undiscovered_device__");
  assert.equal(missing.resourceKey, "");
  assert.equal(missing.total, 0);
  assert.equal(missing.configured, false);
});

test("device display names use resources while GPU models keep their existing behavior", () => {
  const label = evaluate(initializer("deviceResourceLabel"));
  assert.equal(label("rlinf.io/device", true), "端侧设备");
  assert.equal(label("rlinf.io/device", false), "Edge device");
  assert.equal(label("rlinf.io/device-franka", true), "rlinf.io/device-franka");
  assert.equal(label("rlinf.io/device-franka", false), "rlinf.io/device-franka");
  const a = makeNode("a", { "nvidia.com/gpu": "4", "rlinf.io/device": "1" }, "not-a-gpu");
  a.metadata.annotations["rlark.io/gpu-model"] = "A100";
  const [gpu, device] = nodeResources(a, {});
  assert.equal(gpu.model, "A100");
  assert.equal(gpu.total, 4);
  assert.equal(gpu.resourceKey, "nvidia.com/gpu");
  assert.equal(device.model, "rlinf.io/device");
});

test("device pool commits request the exact resource in both placement modes", () => {
  const options = optionsFor([
    makeNode("a", { "rlinf.io/device": "1", "rlinf.io/device-franka": "1" }),
    makeNode("b", { "rlinf.io/device": "1" }),
  ]);
  for (const option of options) {
    let actual;
    const scope = {
      candidates: option.resources, isAvailable, kind: "device", resourceAmount: 1,
      setSelected() {}, selectorToStr, onChange: (placement, mode) => { actual = { placement, mode }; },
    };
    evaluate(initializer("commitModel"), scope)(1, 1);
    assert.equal(actual.mode, "model");
    assert.deepEqual(actual.placement.devices, [{ name: option.model, quantity: "1" }]);
    assert.equal(actual.placement.gpu, "0");
    assert.equal(actual.placement.nodeSelector,
      selectorToStr({ "kubernetes.io/hostname": option.resources.map(resource => resource.node.metadata.name).join(",") }));
    evaluate(initializer("commitSelection"), scope)(new Set(["a"]));
    assert.equal(actual.mode, "manual");
    assert.deepEqual(actual.placement.devices, [{ name: option.model, quantity: "1" }]);
    assert.equal(actual.placement.nodeSelector, "kubernetes.io/hostname=a");
  }
});

test("the real picker renders generic device and node capacity as 1/1 in both languages", () => {
  const require = createRequire(import.meta.url);
  const exports = {};
  runInNewContext(ts.transpileModule(pickerSource, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  }).outputText, {
    exports,
    require: name => {
      if (name === "../utils/nodes") return {
        getGPUResourceKey, getNodeGPUModel: node => managementValue(node, "rlark.io/gpu-model"),
        getNodeLocation: () => "",
      };
      if (name === "../utils/nodeState") return nodeState;
      if (name === "../utils/job") return { parseNodeSelectorStr, selectorToStr };
      if (name === "../utils/resourceAvailability") return { availableResource };
      return require(name);
    },
  });
  for (const zh of [true, false]) {
    const html = renderToStaticMarkup(createElement(exports.ResourcePlacementPicker, {
      zh, cluster: "cluster-a", nodes: [makeNode("a", { "rlinf.io/device": "1" })],
      loading: false, nodeSelector: "", replicas: 1, gpu: "0", devices: [], onChange() {},
    }));
    assert.match(html, /value="device:rlinf.io\/device"/);
    assert.equal((html.match(/<strong>1<\/strong><small>\/ 1<\/small>/g) ?? []).length, 2);
    assert.match(html, zh ? /端侧设备/ : /Edge device/);
    assert.doesNotMatch(html, /未设置设备型号|Device model not set/);
  }
});

test("unconfigured devices constrain nodes without requesting fake resources", () => {
  assert.match(
    pickerSource,
    /!resource\.configured \|\| resource\.free >= nextPerWorker/,
  );
  assert.match(pickerSource, /candidates\[0\]\?\.resourceKey/);
  assert.match(pickerSource, /disabled=\{isUnconfiguredDevice\}/);
  assert.match(pickerSource, /仅按未分类节点调度，设备申请以高级配置为准/);
});

test("edit mode restores the original resource and selected nodes", () => {
  assert.match(pickerSource, /nodeSelector: string/);
  assert.match(pickerSource, /parseNodeSelectorStr\(nodeSelector\)/);
  assert.match(pickerSource, /restoresAutomaticMode/);
  assert.match(pickerSource, /placementMode \?\?/);
  assert.match(pickerSource, /onPlacementModeChange\?\.\("manual"\)/);
  assert.match(pickerSource, /selectedNames\.size === matchingNames\.length/);
  assert.match(pickerSource, /setMode\("manual"\)/);
  assert.match(pickerSource, /selectedNames\.has\(name\)/);
  assert.match(pickerSource, /initializedRef\.current = true/);
});

test("the persisted placement mode is applied even with no nodes left to select", () => {
  // 节点可能已被裁剪或下线。调度方式的恢复不能被“选中集合为空”挡住，否则
  // 「指定节点」会在复制或编辑后静默退化成「自动选择」。
  assert.doesNotMatch(
    pickerSource,
    /setSelectedOptionId\(matchingOption\.id\);\s*if \(selectedNames\.size > 0\)/,
  );
  assert.match(
    pickerSource,
    /const restoredMode =\s*placementMode \?\? \(restoresAutomaticMode \? "model" : "manual"\);\s*setMode\(restoredMode\);/,
  );
  assert.match(pickerSource, /if \(restoredMode === "manual"\) \{/);
});

test("translates the unlabeled GPU placeholder instead of hardcoding Chinese", () => {
  assert.match(pickerSource, /const UNLABELED_GPU = "__unlabeled_gpu__";/);
  assert.match(pickerSource, /getNodeGPUModel\(fullNode\) \|\| UNLABELED_GPU/);
  assert.doesNotMatch(pickerSource, /\|\| "未标注 GPU"/);
  assert.match(pickerSource, /zh \? "未标注 GPU" : "Unlabeled GPU"/);
  // Every display site must map the sentinel back to a localized label.
  assert.equal(pickerSource.match(/=== UNLABELED_GPU/g)?.length, 3);
});

test("new placement defaults to manual node selection", () => {
  assert.match(pickerSource, /useState<Mode>\(placementMode \?\? "manual"\)/);
});

test("unavailable nodes stay hidden until the toggle shows them as disabled cards", () => {
  // 默认隐藏不可用节点；勾选“查看不可用节点”后才渲染为不可选中的卡片，
  // 网格过滤必须同时保留“可用但空闲量不足即隐藏”的既有规则。
  assert.match(
    pickerSource,
    /const \[showUnavailable, setShowUnavailable\] = useState\(false\)/,
  );
  assert.match(
    pickerSource,
    /if \(!isSelectable\(resource\)\) return showUnavailable;\s*return !resource\.configured \|\| resource\.free >= resourceAmount;/,
  );
  // 自动放置与手动选择共用同一个后端 Schedulable 判定，只有不可用节点被禁用。
  assert.match(
    pickerSource,
    /const isAvailable = \(resource: NodeResource\) =>\s*nodeAvailabilityState\(resource\.node\)\.kind !== "unavailable"/,
  );
  assert.match(pickerSource, /const isSelectable = isAvailable/);
  assert.match(
    pickerSource,
    /const disabled = availability\.kind === "unavailable"/,
  );
  assert.match(pickerSource, /查看不可用节点（\$\{unavailableCount\}）/);
  assert.match(
    pickerSource,
    /Show unavailable nodes \(\$\{unavailableCount\}\)/,
  );
  assert.match(pickerSource, /aria-disabled=\{disabled\}/);
  assert.match(
    pickerSource,
    /<CircleAlert\s+size=\{13\}\s+className="node-availability-info"/,
  );
  assert.doesNotMatch(pickerSource, /node-offline-info-wrap/);
  assert.doesNotMatch(pickerSource, /<Info\s/);
  assert.match(
    pickerSource,
    /node-availability-info-tooltip[\s\S]*role="tooltip"/,
  );
});

test("per-worker summary punctuates by locale instead of reusing a full-width colon", () => {
  assert.match(pickerSource, /zh \? "单 Worker：" : "Per worker: "/);
  assert.doesNotMatch(pickerSource, /"Per worker"\}：/);
});

test("node cards keep long node names readable", () => {
  assert.match(
    pickerSource,
    /title=\{reasonText \? `\$\{name\} · \$\{reasonText\}` : name\}/,
  );
  assert.match(pickerSource, /className="placement-node-meta"/);
  assert.match(pickerSource, /className="placement-node-state"/);
});

test("number fields stay clearable while editing", () => {
  // 数字输入框必须经过 IntegerField，由 draft 保存编辑期的原始输入，
  // 失焦后才归一化，否则删除最后一位会被立刻写回 min（0/1）而无法清空。
  assert.match(pickerSource, /function IntegerField\(/);
  assert.match(
    pickerSource,
    /const \[draft, setDraft\] = useState<string \| null>\(null\)/,
  );
  assert.match(pickerSource, /value=\{draft \?\? String\(value\)\}/);
  assert.match(pickerSource, /onBlur=\{\(\) => setDraft\(null\)\}/);
  assert.match(
    pickerSource,
    /raw\.trim\(\) === "" \|\| !Number\.isFinite\(parsed\)\s*\?\s*min/,
  );
  // 两个数字输入框（单 Worker 资源数量、Worker 数量）都必须复用 IntegerField，
  // 全文件只应保留 IntegerField 内部这一处裸 <input type="number">。
  assert.equal(pickerSource.match(/type="number"/g)?.length, 1);
  assert.match(pickerSource, /<IntegerField\s+value=\{resourceAmount\}/);
  assert.match(pickerSource, /<IntegerField\s+value=\{replicas \|\| 1\}/);
});

test("changing resources per worker keeps nodes that still fit", () => {
  // 改单 Worker 资源数量不得清空已选节点：只剔除空闲量不再满足新规格的节点。
  // 编辑期的空值会被 IntegerField 归一化成 min，中间态同样不能误伤选择。
  assert.match(pickerSource, /const selectionWithin = \(amount: number\) =>/);
  assert.match(
    pickerSource,
    /selected\.has\(resource\.node\.metadata\.name\) &&\s*\(!resource\.configured \|\| resource\.free >= amount\)/,
  );
  assert.match(
    pickerSource,
    /commitSelection\(selectionWithin\(nextAmount\), nextAmount\)/,
  );
  // commitSelection 必须能带上新规格，否则 onChange 会回写旧的 gpu/device 数量。
  assert.match(
    pickerSource,
    /const commitSelection = \(next: Set<string>, amount = resourceAmount\)/,
  );
  assert.match(pickerSource, /gpu: kind === "gpu" \? String\(amount\) : "0"/);
});

function placementRoleResource(nodeSelector) {
  return {
    role: "actor",
    cluster: "cluster-a",
    nodeSelector,
    replicas: 1,
    cpu: "8",
    memory: "64Gi",
    gpu: "4",
    devices: [],
    image: "busybox:latest",
    prepareScript: "",
    envs: [],
    mounts: [],
  };
}

function placementCRD(
  placementModes,
  nodeSelector = "kubernetes.io/hostname=node-a",
) {
  return generateJobCRD({
    name: "jo-0123456789abcdef",
    type: "Custom",
    headerRole: "actor",
    roles: ["actor"],
    roleResources: { actor: placementRoleResource(nodeSelector) },
    runScript: "echo ready",
    domain: "",
    placementModes,
  });
}

// 「自动选择」与「指定节点」写出同一份 hostname nodeSelector，所以调度方式必须
// 单独持久化，否则复制或编辑任务时只能靠歧义的推断还原。
test("the placement mode survives a round trip through the job resource", () => {
  const manual = placementCRD({ actor: "manual" });
  assert.equal(
    manual.metadata.annotations["rlark.io/placement-modes"],
    '{"actor":"manual"}',
  );
  assert.deepEqual(crdToJob(manual).placementModes, { actor: "manual" });

  const model = placementCRD({ actor: "model" });
  assert.deepEqual(crdToJob(model).placementModes, { actor: "model" });
});

test("a job without the placement annotation reports no recorded mode", () => {
  const crd = placementCRD(undefined);
  assert.equal(crd.metadata.annotations, undefined);
  assert.equal(crdToJob(crd).placementModes, undefined);
});

test("an unreadable placement annotation falls back instead of throwing", () => {
  const crd = placementCRD({ actor: "manual" });
  crd.metadata.annotations["rlark.io/placement-modes"] = "not json";
  assert.equal(crdToJob(crd).placementModes, undefined);
  crd.metadata.annotations["rlark.io/placement-modes"] = '{"actor":"whatever"}';
  assert.equal(crdToJob(crd).placementModes, undefined);
});

test("the placement annotation coexists with the display name annotation", () => {
  const crd = generateJobCRD({
    name: "jo-0123456789abcdef",
    displayName: "训练任务",
    type: "Custom",
    headerRole: "actor",
    roles: ["actor"],
    roleResources: { actor: placementRoleResource("") },
    runScript: "echo ready",
    domain: "",
    placementModes: { actor: "model" },
  });
  assert.deepEqual(crd.metadata.annotations, {
    "rlark.io/display-name": "训练任务",
    "rlark.io/placement-modes": '{"actor":"model"}',
  });
});

test("only GPU specifications expose quantity input while devices use fixed requests", () => {
  assert.match(pickerSource, /kind === "gpu" && \(\s*<label className="placement-field">/);
  assert.match(pickerSource, /"单 Worker GPU 数量" : "GPUs per worker"/);
  assert.equal(pickerSource.match(/quantity: "1"/g)?.length, 4);
  assert.doesNotMatch(pickerSource, /quantity: String\(/);
  assert.match(pickerSource, /usingDevices \? "使用设备" : "不使用设备"/);
  assert.match(pickerSource, /"model",\s*\);/);
  assert.match(pickerSource, /"manual",\s*\);/);
});
