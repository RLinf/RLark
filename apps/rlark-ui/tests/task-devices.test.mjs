import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import ts from "typescript";
import * as taskDevices from "../dist/test/utils/taskDevices.js";
import { availableResource } from "../dist/test/utils/resourceAvailability.js";
import { nodeAvailabilityState } from "../dist/test/utils/nodeState.js";
import { imageReferenceHasWhitespace } from "../dist/test/utils/imageReference.js";
import {
  deviceRequestError,
  isEmbodiedDevice,
  mergePlacementDevices,
  placementDevice,
} from "../dist/test/utils/taskDevices.js";
import {
  clusterNodeNamespaces,
  generateJobCRD,
  isSchedulableClusterValue,
  matchNodeSelector,
  parseNodeSelectorStr,
  selectorToStr,
} from "../dist/test/utils/job.js";
import { crdToJob } from "../dist/test/utils/crd.js";

const devices = [
  { name: "rlinf.io/device-franka", quantity: "1" },
  { name: "rlinf.io/device-camera", quantity: "2" },
];
const resource = {
  role: "actor",
  cluster: "cluster-a",
  nodeSelector: "kubernetes.io/hostname=a",
  replicas: 1,
  cpu: "1",
  memory: "1Gi",
  gpu: "1",
  devices,
  placementDevice: "",
  image: "busybox",
  prepareScript: "",
  envs: [],
  mounts: [],
  advanced: { sharedMemorySize: "64Mi" },
};
function generate(rr = resource) {
  return generateJobCRD({
    name: "test",
    type: "Custom",
    headerRole: "actor",
    roles: ["actor"],
    roleResources: { actor: rr },
    runScript: "true",
    domain: "",
  });
}

test("device rows validate exact prefixes, uniqueness, and positive integer quantities", () => {
  for (const name of ["rlinf.io/device", "rlinf.io/device-franka"])
    assert.equal(isEmbodiedDevice(name), true);
  for (const name of [
    "rlinf.io/device-",
    "rlinf.io/devices",
    "nvidia.com/gpu",
    "rlinf.io/device_a",
  ])
    assert.equal(isEmbodiedDevice(name), false);
  assert.equal(deviceRequestError(devices), undefined);
  assert.equal(deviceRequestError([...devices, devices[0]]), "duplicate");
  for (const quantity of ["0", "-1", "1.5", "", "NaN", "1e2"])
    assert.equal(
      deviceRequestError([{ name: devices[0].name, quantity }]),
      "quantity",
    );
  assert.equal(
    deviceRequestError(
      [{ name: devices[0].name, quantity: "0" }],
      devices[0].name,
    ),
    undefined,
  );
});

test("changing a primary specification retains advanced device requests", () => {
  assert.deepEqual(mergePlacementDevices(devices, [], devices[0].name), [
    devices[1],
  ]);
  assert.deepEqual(mergePlacementDevices(devices, [devices[0]], ""), devices);
  assert.equal(placementDevice({ gpu: "1", devices }), "");
  assert.equal(placementDevice({ gpu: "0", devices, placementDevice: "" }), "");
  assert.equal(placementDevice({ gpu: "0", devices }), devices[0].name);
});

const createSource = ts.createSourceFile(
  "CreateJob.tsx",
  readFileSync(new URL("../src/pages/CreateJob.tsx", import.meta.url), "utf8"),
  ts.ScriptTarget.Latest,
  true,
  ts.ScriptKind.TSX,
);
const pickerSource = ts.createSourceFile(
  "ResourcePlacementPicker.tsx",
  readFileSync(
    new URL("../src/components/ResourcePlacementPicker.tsx", import.meta.url),
    "utf8",
  ),
  ts.ScriptTarget.Latest,
  true,
  ts.ScriptKind.TSX,
);

function findNode(source, predicate) {
  let found;
  function visit(node) {
    if (found) return;
    if (predicate(node)) found = node;
    else ts.forEachChild(node, visit);
  }
  visit(source);
  return found;
}

function evaluate(expression, source, scope) {
  assert.ok(expression);
  const code = ts.transpileModule(
    `const value = (${expression.getText(source)});`,
    { compilerOptions: { target: ts.ScriptTarget.ES2022 } },
  ).outputText;
  return new Function(...Object.keys(scope), `${code}\nreturn value;`)(
    ...Object.values(scope),
  );
}

function initializer(source, name) {
  return findNode(
    source,
    (node) =>
      ts.isVariableDeclaration(node) && node.name.getText(source) === name,
  )?.initializer;
}

const node = (gpu = "1", camera = "0") => ({
  metadata: { name: "a", namespace: "cluster-a" },
  status: {
    allocatable: {
      "nvidia.com/gpu": gpu,
      "rlinf.io/device-franka": "1",
      "rlinf.io/device-camera": "1",
    },
    used: { "rlinf.io/device-camera": camera === "0" ? "1" : "0" },
    observedNodeLabels: { "kubernetes.io/hostname": "a" },
    conditions: [{ type: "Schedulable", status: "True" }],
  },
});
const cameraResource = {
  ...resource,
  devices: [{ name: "rlinf.io/device-camera", quantity: "1" }],
  advanced: {},
};

function validate(rr, nodes = [node()], mode = "model") {
  return evaluate(initializer(createSource, "validateStep"), createSource, {
    ...taskDevices,
    availableResource,
    imageReferenceHasWhitespace,
    clusterNodeNamespaces,
    isSchedulableClusterValue,
    matchNodeSelector,
    parseNodeSelectorStr,
    roles: [{ id: "actor", name: "actor" }],
    roleResources: { actor: rr },
    zh: false,
    clustersLoaded: true,
    nodesLoading: false,
    availableClusters: [
      { id: "cluster-a", name: "cluster-a", phase: "Online" },
    ],
    placementNodes: nodes,
    reclaimableResources: {},
    placementModes: { actor: mode },
    effectiveHeader: "actor",
    canBeHeader: () => true,
  })(2);
}

function pickerScope(rr, nodes = [node()], kind = "gpu") {
  let current = { actor: rr };
  const picker = findNode(
    createSource,
    (node) =>
      ts.isJsxSelfClosingElement(node) &&
      node.tagName.getText(createSource) === "ResourcePlacementPicker",
  );
  const change = picker.attributes.properties.find(
    (prop) => ts.isJsxAttribute(prop) && prop.name.text === "onChange",
  ).initializer.expression;
  const onChange = evaluate(change, createSource, {
    role: "actor",
    ...taskDevices,
    placementNodes: nodes,
    reclaimableResources: {},
    setRoleResources: (update) => {
      current = update(current);
    },
  });
  const scope = {
    ...taskDevices,
    candidates: nodes.map((node) => ({
      node,
      configured: kind !== "compute",
      free: availableResource(node.status.allocatable["nvidia.com/gpu"]),
      resourceKey: kind === "gpu" ? "nvidia.com/gpu" : "",
    })),
    isAvailable: evaluate(
      initializer(pickerSource, "isAvailable"),
      pickerSource,
      {
        nodeAvailabilityState,
      },
    ),
    additionalDevices: rr.devices,
    reclaimableResources: {},
    kind,
    resourceAmount: 1,
    setSelected: () => {},
    selectorToStr,
    onChange,
  };
  const supports = initializer(pickerSource, "supportsAdditionalDevices");
  if (supports)
    scope.supportsAdditionalDevices = evaluate(supports, pickerSource, scope);
  return { scope, current: () => current.actor };
}

test("automatic placement retains its GPU pool when an additional camera is exhausted", () => {
  const { scope, current } = pickerScope(cameraResource);
  evaluate(initializer(pickerSource, "commitModel"), pickerSource, scope)(1, 1);
  const rr = current();
  assert.equal(rr.nodeSelector, "kubernetes.io/hostname=a");
  assert.deepEqual(rr.devices, cameraResource.devices);
  assert.equal(validate(rr), "");
  const task = generate(rr).spec.tasks[0];
  assert.deepEqual(task.placement.nodeSelector, {
    "kubernetes.io/hostname": "a",
  });
  for (const field of ["requests", "limits"]) {
    assert.equal(
      task.workload.template.spec.containers[0].resources[field][
        "nvidia.com/gpu"
      ],
      "1",
    );
    assert.equal(
      task.workload.template.spec.containers[0].resources[field][
        "rlinf.io/device-camera"
      ],
      "1",
    );
  }
});

test("manual placement keeps selected GPU nodes when an additional camera is exhausted", () => {
  const { scope, current } = pickerScope(cameraResource);
  const selected = evaluate(
    initializer(pickerSource, "selectionWithin"),
    pickerSource,
    {
      ...scope,
      selected: new Set(["a"]),
    },
  )(1);
  assert.deepEqual([...selected], ["a"]);
  evaluate(
    initializer(pickerSource, "commitSelection"),
    pickerSource,
    scope,
  )(selected);
  assert.equal(validate(current(), [node()], "manual"), "");
  assert.deepEqual(current().devices, cameraResource.devices);
});

test("compute placement does not treat an additional camera as the primary resource", () => {
  const rr = { ...cameraResource, gpu: "0" };
  const { scope, current } = pickerScope(rr, [node()], "compute");
  evaluate(initializer(pickerSource, "commitModel"), pickerSource, scope)(1, 0);
  assert.equal(current().nodeSelector, "kubernetes.io/hostname=a");
  assert.equal(validate(current()), "");
});

test("unconstrained API tasks retain the original conditional capacity validation", () => {
  assert.equal(validate({ ...cameraResource, nodeSelector: "" }), "");
});

test("primary GPU shortage still rejects explicitly constrained tasks", () => {
  assert.match(validate(cameraResource, [node("0")]), /only 0 are free/);
});

test("primary embodied resources retain capacity validation without checking additional devices", () => {
  const rr = {
    ...resource,
    gpu: "0",
    placementDevice: devices[0].name,
    advanced: {},
  };
  assert.equal(validate(rr), "");
  const empty = node();
  empty.status.allocatable[devices[0].name] = "0";
  assert.match(validate(rr, [empty]), /only 0 are free/);
});

test("additional device quantity validation remains mandatory", () => {
  assert.match(
    validate({
      ...cameraResource,
      devices: [{ name: "rlinf.io/device-camera", quantity: "0" }],
    }),
    /positive integer/,
  );
});

test("invalid hostname and label constraints still reject before capacity checks", () => {
  assert.match(
    validate({
      ...cameraResource,
      nodeSelector: "kubernetes.io/hostname=missing",
    }),
    /not schedulable/,
  );
  assert.match(
    validate({ ...cameraResource, nodeSelector: "zone=missing" }),
    /matches no schedulable nodes/,
  );
});

test("devices and primary provenance survive CRD roundtrip without a device Environment", () => {
  const crd = generate();
  const task = crd.spec.tasks[0];
  assert.equal(
    task.workload.template.spec.containers[0].resources.requests[
      devices[1].name
    ],
    "2",
  );
  assert.equal(
    task.environments.some((e) => e.type === "rlinf.io/embodied-runtime"),
    false,
  );
  const decoded = crdToJob(crd).resources[0];
  assert.deepEqual(decoded.devices, devices);
  assert.equal(decoded.placementDevice, "");
  assert.equal(decoded.advanced.sharedMemorySize, "64Mi");
  const cloned = generate({ ...decoded, envs: decoded.env });
  assert.deepEqual(cloned.spec.tasks[0].environments, task.environments);
});

test("no device and zero-quantity debugging do not request initialization", () => {
  for (const requests of [[], [{ name: devices[0].name, quantity: "0" }]]) {
    const task = generate({ ...resource, devices: requests }).spec.tasks[0];
    assert.equal(
      task.environments.some((e) => e.type === "rlinf.io/embodied-runtime"),
      false,
    );
  }
});

test("creation picker retains primary ownership and additional device parameter validation", () => {
  const source = readFileSync(
    new URL("../src/pages/CreateJob.tsx", import.meta.url),
    "utf8",
  );
  assert.match(source, /applyDevicePlacement/);
  assert.match(source, /deviceRequestError/);
  assert.doesNotMatch(source, /deviceSetupMode/);
});

test("device editor has independent fields, wrapping inventory, and keyboard-accessible disclosure", () => {
  const source = readFileSync(
    new URL("../src/pages/CreateJob.tsx", import.meta.url),
    "utf8",
  );
  const styles = readFileSync(
    new URL("../src/styles/jobs/create.css", import.meta.url),
    "utf8",
  );
  const editor = source.slice(
    source.indexOf('className="job-device-editor"'),
    source.indexOf('className="job-shared-memory-settings"'),
  );
  assert.doesNotMatch(
    editor,
    /job-device-quantity|type="number"|disabled=\{primary\}/,
  );
  assert.match(editor, /job-device-details/);
  assert.match(editor, /job-device-capacity/);
  assert.doesNotMatch(editor, /mount-field-box|mount-row|gridTemplateColumns/);
  assert.match(source, /aria-expanded=\{Boolean\(advancedOpen\[role\]\)\}/);
  assert.match(styles, /grid-template-columns: minmax\(0, 1fr\) 40px/);
  assert.match(styles, /overflow-wrap: anywhere/);
  assert.match(styles, /@media \(max-width: 640px\)/);
  const sharedMemory = source.slice(
    source.indexOf('className="job-shared-memory-settings"'),
    source.indexOf("{step === 3"),
  );
  assert.doesNotMatch(sharedMemory, /setAdvancedOpen/);
});

test("shared memory has a peer heading and preserves conditional node capacity", () => {
  const source = readFileSync(
    new URL("../src/pages/CreateJob.tsx", import.meta.url),
    "utf8",
  );
  const section = source.slice(
    source.indexOf('className="job-shared-memory-settings"'),
    source.indexOf("{step === 3"),
  );
  const styles = readFileSync(
    new URL("../src/styles/jobs/create.css", import.meta.url),
    "utf8",
  );
  assert.match(section, /<strong className="job-advanced-title">/);
  assert.match(
    styles,
    /\.job-advanced-heading strong,\s*\.job-advanced-title \{/,
  );
  assert.match(section, /shmCapacityMi > 0 && \(/);
  assert.match(section, /Node memory limit:/);
  assert.doesNotMatch(
    section,
    /Node memory limit unavailable|Loading node memory limit/,
  );
});

const deviceNode = (
  name,
  device = "rlinf.io/device-franka",
  gpu = "4",
  available = "1",
) => ({
  metadata: { name, namespace: "cluster-a" },
  status: {
    allocatable: {
      "nvidia.com/gpu": gpu,
      ...(device ? { [device]: available } : {}),
    },
    used: {},
    conditions: [{ type: "Schedulable", status: "True" }],
    observedNodeLabels: { "kubernetes.io/hostname": name },
  },
});
const emptyDeviceResource = {
  ...resource,
  devices: [],
  placementDevice: "",
  gpu: "4",
};
const placementFor = (names, replicas = names.length, gpu = "4") => ({
  nodeSelector: `kubernetes.io/hostname=${names.join(",")}`,
  replicas,
  gpu,
  devices: [],
});

test("manual nodes automatically use one common device or none", () => {
  const a = deviceNode("a"),
    b = deviceNode("b");
  const placement = placementFor(["a", "b"]);
  const result = taskDevices.applyDevicePlacement(
    emptyDeviceResource,
    placement,
    "manual",
    [a, b],
  );
  assert.deepEqual(result.devices, [{ name: devices[0].name, quantity: "1" }]);
  assert.equal(result.nodeSelector, placement.nodeSelector);
  assert.equal(result.gpu, "4");
  for (const other of [
    deviceNode("b", ""),
    deviceNode("b", devices[1].name),
    deviceNode("b", devices[0].name, "4", "0"),
    deviceNode("b", devices[0].name, "2"),
  ]) {
    const result = taskDevices.applyDevicePlacement(
      emptyDeviceResource,
      placement,
      "manual",
      [a, other],
    );
    assert.deepEqual(result.devices, []);
    assert.equal(result.nodeSelector, placement.nodeSelector);
  }
  assert.deepEqual(
    taskDevices.applyDevicePlacement(emptyDeviceResource, placement, "manual", [
      a,
    ]).devices,
    [],
  );
});

test("automatic selection counts distinct GPU and device eligible nodes", () => {
  const nodes = [
    deviceNode("a"),
    deviceNode("b"),
    deviceNode("c", ""),
    deviceNode("d", devices[0].name, "2"),
  ];
  const placement = placementFor(["a", "b", "c", "d"], 2);
  const result = taskDevices.applyDevicePlacement(
    emptyDeviceResource,
    placement,
    "model",
    nodes,
  );
  assert.equal(result.nodeSelector, "kubernetes.io/hostname=a,b");
  assert.deepEqual(result.devices, [{ name: devices[0].name, quantity: "1" }]);
  assert.equal(result.placementDevice, "");
  const insufficient = taskDevices.applyDevicePlacement(
    emptyDeviceResource,
    { ...placement, replicas: 3 },
    "model",
    nodes,
  );
  assert.deepEqual(insufficient.devices, []);
  assert.equal(insufficient.nodeSelector, placement.nodeSelector);
  const manyDevices = deviceNode("a", devices[0].name, "8", "8");
  assert.equal(
    taskDevices.automaticDeviceSelection(
      [manyDevices, manyDevices],
      "model",
      2,
      "4",
    ),
    undefined,
  );
});

test("automatic device selection supports generic resources reclaiming and deterministic choice", () => {
  const a = deviceNode("a", "rlinf.io/device", "0", "1");
  assert.equal(
    taskDevices.automaticDeviceSelection([a], "manual", 1, "0").name,
    "rlinf.io/device",
  );
  a.status.used["rlinf.io/device"] = "1";
  assert.equal(
    taskDevices.automaticDeviceSelection([a], "manual", 1, "0"),
    undefined,
  );
  assert.equal(
    taskDevices.automaticDeviceSelection([a], "manual", 1, "0", {
      "cluster-a/a": { "rlinf.io/device": 1 },
    }).name,
    "rlinf.io/device",
  );
  a.status.conditions = [{ type: "Schedulable", status: "False" }];
  assert.equal(
    taskDevices.automaticDeviceSelection([a], "manual", 1, "0"),
    undefined,
  );
  const b = deviceNode("b");
  b.status.allocatable[devices[1].name] = "1";
  const c = deviceNode("c", devices[1].name);
  assert.equal(
    taskDevices.automaticDeviceSelection([b, c], "model", 1, "4").name,
    devices[1].name,
  );
  c.status.allocatable[devices[0].name] = "1";
  assert.equal(
    taskDevices.automaticDeviceSelection([c, b], "model", 2, "4").name,
    devices[1].name,
  );
  const foreign = { ...b, metadata: { name: "b", namespace: "other" } };
  assert.deepEqual(
    taskDevices.applyDevicePlacement(
      emptyDeviceResource,
      placementFor(["b"]),
      "manual",
      [foreign],
    ).devices,
    [],
  );
});

test("manual edits and removal opt out of automatic device filling", () => {
  const a = deviceNode("a");
  const placement = placementFor(["a"], 1);
  let result = taskDevices.applyDevicePlacement(
    emptyDeviceResource,
    placement,
    "model",
    [a],
  );
  result = {
    ...result,
    devices: [],
    automaticDevice: undefined,
    placementDevice: "",
    deviceSelectionEdited: true,
  };
  for (const mode of ["manual", "model"]) {
    const after = taskDevices.applyDevicePlacement(result, placement, mode, [
      a,
    ]);
    assert.deepEqual(after.devices, []);
    assert.equal(after.nodeSelector, placement.nodeSelector);
    assert.equal(after.gpu, "4");
  }
  const manual = {
    ...emptyDeviceResource,
    devices: [{ name: devices[1].name, quantity: "1" }],
  };
  assert.deepEqual(
    taskDevices.applyDevicePlacement(manual, placement, "model", [a]).devices,
    manual.devices,
  );
  const restored = { ...resource, deviceSelectionEdited: true };
  assert.deepEqual(
    taskDevices.applyDevicePlacement(restored, placement, "model", [a]).devices,
    restored.devices,
  );
  const poolPlacement = {
    ...placement,
    gpu: "0",
    devices: [{ name: devices[0].name, quantity: "1" }],
  };
  assert.deepEqual(
    taskDevices.applyDevicePlacement(result, poolPlacement, "model", [a])
      .devices,
    [],
  );
});

test("automatic defaults update or disappear without changing GPU requests", () => {
  const placement = placementFor(["a"]);
  let result = taskDevices.applyDevicePlacement(
    emptyDeviceResource,
    placement,
    "manual",
    [deviceNode("a")],
  );
  result = taskDevices.applyDevicePlacement(result, placement, "manual", [
    deviceNode("a", devices[1].name),
  ]);
  assert.deepEqual(result.devices, [{ name: devices[1].name, quantity: "1" }]);
  for (const field of ["requests", "limits"]) {
    const requests =
      generate(result).spec.tasks[0].workload.template.spec.containers[0]
        .resources[field];
    assert.equal(requests[devices[1].name], "1");
    assert.equal(requests["nvidia.com/gpu"], "4");
  }
  result = taskDevices.applyDevicePlacement(result, placement, "manual", [
    deviceNode("a", ""),
  ]);
  assert.deepEqual(result.devices, []);
  assert.equal(result.gpu, "4");
});

test("actual picker callbacks infer devices with their current placement mode", () => {
  const a = deviceNode("a");
  const b = deviceNode("b", "");
  const { scope, current } = pickerScope(emptyDeviceResource, [a, b]);
  evaluate(initializer(pickerSource, "commitModel"), pickerSource, scope)(1, 4);
  assert.equal(current().nodeSelector, "kubernetes.io/hostname=a");
  assert.deepEqual(current().devices, [
    { name: devices[0].name, quantity: "1" },
  ]);
  evaluate(
    initializer(pickerSource, "commitSelection"),
    pickerSource,
    scope,
  )(new Set(["a", "b"]), 4);
  assert.equal(current().nodeSelector, "kubernetes.io/hostname=a,b");
  assert.deepEqual(current().devices, []);
});

test("device pool callbacks request one device and respect explicit removal", () => {
  const a = deviceNode("a");
  const { scope, current } = pickerScope(
    { ...emptyDeviceResource, gpu: "0" },
    [a],
    "device",
  );
  scope.candidates[0] = {
    ...scope.candidates[0],
    resourceKey: devices[0].name,
    free: 8,
  };
  scope.resourceAmount = 1;
  for (const [name, args] of [
    ["commitModel", [1, 1]],
    ["commitSelection", [new Set(["a"]), 1]],
  ]) {
    evaluate(initializer(pickerSource, name), pickerSource, scope)(...args);
    assert.deepEqual(current().devices, [
      { name: devices[0].name, quantity: "1" },
    ]);
    assert.equal(current().gpu, "0");
    assert.equal(current().placementDevice, devices[0].name);
  }
  const update = evaluate(initializer(createSource, "updateRR"), createSource, {
    setRoleResources: (callback) => {
      const result = callback({ actor: current() });
      scope.onChange = (placement, mode) => {
        const after = taskDevices.applyDevicePlacement(
          result.actor,
          placement,
          mode,
          [a],
        );
        assert.deepEqual(after.devices, []);
      };
      assert.equal(result.actor.deviceSelectionEdited, true);
      assert.equal(result.actor.placementDevice, "");
      assert.equal(result.actor.automaticDevice, undefined);
    },
  });
  update("actor", "devices", []);
  evaluate(initializer(pickerSource, "commitModel"), pickerSource, scope)(1, 1);
});

test("restoring and synchronizing device selection never changes the GPU amount", () => {
  const amount = evaluate(
    initializer(pickerSource, "requestedResourceAmount"),
    pickerSource,
    {},
  );
  assert.equal(amount("4", "1"), 4);
  assert.equal(amount("0", "2"), 1);
  const effect = findNode(
    pickerSource,
    (node) =>
      ts.isCallExpression(node) &&
      node.expression.getText(pickerSource) === "useEffect" &&
      node.arguments[0]
        .getText(pickerSource)
        .includes('selectedOptionId.startsWith("device:")'),
  ).arguments[0];
  for (const [selectedOptionId, gpu, externalDeviceAmount, expected] of [
    ["gpu:A100", "4", "1", 4],
    ["gpu:A100", "4", undefined, 4],
    ["device:rlinf.io/device-franka", "0", "2", 1],
    ["device:__undiscovered_device__", "0", undefined, 0],
  ]) {
    let actual;
    evaluate(effect, pickerSource, {
      selectedOptionId,
      gpu,
      externalDeviceAmount,
      requestedResourceAmount: amount,
      setResourceAmount: (value) => {
        actual = value;
      },
    })();
    assert.equal(actual, expected);
  }
  const initialize = findNode(
    pickerSource,
    (node) =>
      ts.isCallExpression(node) &&
      node.expression.getText(pickerSource) === "useEffect" &&
      node.arguments[0].getText(pickerSource).includes("const requestedDevice"),
  ).arguments[0];
  let option;
  const candidate = {
    node: deviceNode("a"),
    configured: true,
    free: 8,
    resourceKey: devices[0].name,
  };
  evaluate(initialize, pickerSource, {
    initializedRef: { current: false },
    skipInitialCommitRef: { current: false },
    resourceOptions: [
      { id: "device:rlinf.io/device-franka", kind: "device", resources: [candidate] },
      { id: "gpu:A100", kind: "gpu", resources: [candidate] },
    ],
    nodeSelector: "kubernetes.io/hostname=a",
    devices: [devices[0]],
    gpu: "4",
    resourceAmount: 4,
    placementMode: "manual",
    parseNodeSelectorStr,
    quantity: Number,
    isAvailable: () => true,
    setSelectedOptionId: (value) => {
      option = value;
    },
    setMode: () => {},
    onPlacementModeChange: undefined,
    setSelected: () => {},
    setResourceAmount: () => {},
  })();
  assert.equal(option, "gpu:A100");
});

test("clone reconstruction protects original device requests from later placement updates", () => {
  const clone = findNode(
    createSource,
    (node) =>
      ts.isBinaryExpression(node) &&
      node.left.getText(createSource) === "cloneRR[res.role]",
  ).right;
  const original = { ...resource, env: [], mounts: [] };
  const restored = evaluate(clone, createSource, { res: original });
  assert.equal(restored.deviceSelectionEdited, true);
  assert.deepEqual(restored.devices, original.devices);
  const result = taskDevices.applyDevicePlacement(
    restored,
    placementFor(["a"], 1),
    "model",
    [deviceNode("a")],
  );
  assert.deepEqual(result.devices, original.devices);
  assert.equal(
    generate(result).spec.tasks[0].workload.template.spec.containers[0]
      .resources.requests[devices[1].name],
    "2",
  );
});

test("automatic placement summary uses final hostname candidates without changing commits", () => {
  const a = deviceNode("a"), b = deviceNode("b", "");
  const candidates = [a, b].map(node => ({ node, configured: true, free: 4 }));
  const scope = {
    nodeSelector: "kubernetes.io/hostname=a",
    mode: "model", candidates, parseNodeSelectorStr,
    resourceAmount: 4, isAvailable: () => true,
  };
  const summary = (selector, mode) => {
    scope.nodeSelector = selector;
    scope.mode = mode;
    scope.placementNames = evaluate(initializer(pickerSource, "placementNames"), pickerSource, scope);
    scope.summaryCandidates = evaluate(initializer(pickerSource, "summaryCandidates"), pickerSource, scope);
    return {
      names: evaluate(initializer(pickerSource, "eligibleNames"), pickerSource, scope),
      free: evaluate(initializer(pickerSource, "free"), pickerSource, scope),
    };
  };
  assert.deepEqual(summary("kubernetes.io/hostname=a", "model"), { names: ["a"], free: 4 });
  assert.deepEqual(summary("kubernetes.io/hostname= a,b", "model"), { names: ["a", "b"], free: 8 });
  assert.deepEqual(summary("", "model"), { names: ["a", "b"], free: 8 });
  assert.deepEqual(summary("kubernetes.io/hostname=a", "manual"), { names: ["a", "b"], free: 8 });
  assert.deepEqual(summary("kubernetes.io/hostname=missing", "model"), { names: [], free: 0 });
  // Summary narrowing must not narrow the pool used by the next worker-count commit.
  assert.deepEqual(scope.candidates, candidates);
  const { scope: picker, current } = pickerScope(emptyDeviceResource, [a, b]);
  const commit = evaluate(initializer(pickerSource, "commitModel"), pickerSource, picker);
  commit(1, 4);
  assert.equal(current().nodeSelector, "kubernetes.io/hostname=a");
  commit(2, 4);
  assert.equal(current().nodeSelector, "kubernetes.io/hostname=a,b");
  assert.deepEqual(current().devices, []);
});

test("automatic device explanation is a closed keyboard-accessible click disclosure", () => {
  const hint = findNode(createSource, node =>
    ts.isJsxElement(node) && node.openingElement.tagName.getText(createSource) === "details" &&
    node.openingElement.attributes.properties.some(prop =>
      ts.isJsxAttribute(prop) && prop.name.text === "className" && prop.initializer.text === "job-auto-device-hint"),
  );
  assert.ok(hint);
  const attributes = hint.openingElement.attributes.properties;
  assert.equal(attributes.some(prop => ts.isJsxAttribute(prop) && prop.name.text === "open"), false);
  assert.match(hint.getText(createSource), /<summary[\s\S]*自动设备选择说明/);
  assert.match(hint.getText(createSource), /已根据节点自动使用设备/);
  let closed = 0, focused = 0, stopped = 0;
  const currentTarget = {
    open: true, removeAttribute: name => { assert.equal(name, "open"); closed++; },
    querySelector: () => ({ focus: () => { focused++; } }), contains: target => target === "inside",
  };
  const callback = name => evaluate(attributes.find(prop =>
    ts.isJsxAttribute(prop) && prop.name.text === name).initializer.expression, createSource, {});
  callback("onKeyDown")({ key: "Escape", currentTarget,
    stopPropagation: () => { stopped++; }, preventDefault: () => {} });
  assert.equal(closed, 1);
  assert.equal(focused, 1);
  assert.equal(stopped, 1);
  callback("onBlur")({ currentTarget, relatedTarget: "inside" });
  assert.equal(closed, 1);
  callback("onBlur")({ currentTarget, relatedTarget: null });
  assert.equal(closed, 2);
});
