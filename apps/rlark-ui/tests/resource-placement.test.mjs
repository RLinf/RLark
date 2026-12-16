import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { generateJobCRD } from "../dist/test/utils/job.js";
import { crdToJob } from "../dist/test/utils/crd.js";

const pickerSource = await readFile(
  new URL("../src/components/ResourcePlacementPicker.tsx", import.meta.url),
  "utf8",
);

test("lists nodes without discovered device resources", () => {
  assert.match(pickerSource, /else if \(resources\.length === 0\)/);
  assert.match(pickerSource, /model: "__undiscovered_device__"/);
  assert.match(pickerSource, /resourceKey: ""/);
  assert.match(pickerSource, /"未分类"/);
  assert.match(pickerSource, /"未发现设备"/);
});

test("shows a truthful placeholder when a device resource has no model", () => {
  assert.match(
    pickerSource,
    /const deviceModel = getNodeDeviceModel\(fullNode\)/,
  );
  assert.match(pickerSource, /resourceKey: deviceModel \? deviceKey : ""/);
  assert.match(pickerSource, /configured: Boolean\(deviceModel\)/);
  assert.match(pickerSource, /"未设置设备型号"/);
  assert.match(pickerSource, /仅按未设置设备型号的节点调度，不申请设备资源/);
  assert.match(pickerSource, /resourceAmount} × \$\{displayModel}/);
});

test("unconfigured devices constrain nodes without requesting fake resources", () => {
  assert.match(
    pickerSource,
    /!resource\.configured \|\| resource\.free >= nextPerWorker/,
  );
  assert.match(pickerSource, /candidates\[0\]\?\.resourceKey/);
  assert.match(pickerSource, /disabled=\{isUnconfiguredDevice\}/);
  assert.match(pickerSource, /仅按未分类节点调度，不申请未发现的设备资源/);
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
