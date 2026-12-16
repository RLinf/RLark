import assert from "node:assert/strict";
import test from "node:test";
import {
  formatResourceQuantity,
  getNodeDiskUsage,
  getNodeResourceSummary,
  getResourceUsagePercent,
  isDiskUsageWarning,
  selectDeviceResourceKey,
} from "../dist/test/utils/nodeResources.js";

test("node-only missing inventory is unknown rather than no devices", () => {
  for (const runtime of ["Docker", "Raw"]) {
    const node = { metadata: { name: "service" }, spec: { runtime: { type: runtime } } };
    assert.equal(getNodeResourceSummary(node, false).primary, "Device inventory not reported");
    assert.equal(getNodeResourceSummary(node, true).primary, "设备信息未上报");
    assert.equal(getNodeResourceSummary({ ...node, status: { capacity: {} } }, false).primary, "No devices");
    assert.match(getNodeResourceSummary({ ...node, status: { capacity: { "nvidia.com/gpu": "1" } } }, false).primary, /1 \/ 1 GPU/);
  }
  assert.equal(getNodeResourceSummary({ metadata: { name: "kubernetes" }, spec: {} }, false).primary, "No devices");
});

test("formats Kubernetes binary quantities without inflating them", () => {
  assert.equal(
    formatResourceQuantity("ephemeral-storage", "3748906852Ki", true),
    "3575 GiB",
  );
  assert.equal(formatResourceQuantity("memory", "1Gi", true), "1.0 GiB");
  assert.equal(formatResourceQuantity("memory", "1000M", true), "0.9 GiB");
});

test("localizes the CPU core unit", () => {
  assert.equal(formatResourceQuantity("cpu", "8", true), "8 核");
  assert.equal(formatResourceQuantity("cpu", "8", false), "8 cores");
});

test("calculates scheduled allocation against allocatable capacity", () => {
  assert.equal(
    getResourceUsagePercent("ephemeral-storage", "90Gi", "100Gi"),
    90,
  );
  assert.equal(
    getResourceUsagePercent("ephemeral-storage", "89%", "100Gi"),
    89,
  );
});

test("reports device scheduling availability from allocatable minus allocated requests", () => {
  const summary = getNodeResourceSummary(
    {
      metadata: { name: "reserved-gpu" },
      spec: {},
      status: {
        capacity: { "nvidia.com/gpu": "8" },
        allocatable: { "nvidia.com/gpu": "6" },
        used: { "nvidia.com/gpu": "2" },
      },
    },
    false,
  );
  assert.equal(summary.lines[0].amount, "4 / 8 GPU");
});

test("the disk reminder combines the pressure conclusion with monitoring samples", () => {
  const node = {
    metadata: { name: "disk-warning" },
    spec: {},
    status: {
      storage: {
        capacityBytes: 1000,
        usedBytes: 995,
        availableBytes: 5,
      },
    },
  };
  // kubelet keeps its own eviction threshold, so a node can be nearly full long
  // before it reports DiskPressure. Every place that shows the reminder has to
  // reach the same conclusion, otherwise the node detail page warns while the
  // job detail page stays silent for the same node.
  assert.equal(isDiskUsageWarning(node), true);
  node.status.conditions = [
    {
      type: "ResourcePressure",
      status: "True",
      reason: "ResourcePressureDetected",
    },
  ];
  assert.equal(isDiskUsageWarning(node), true);
  // A False conclusion does not clear the reminder while the disk is full.
  node.status.conditions[0].status = "False";
  node.status.conditions[0].reason = "NoResourcePressure";
  assert.equal(isDiskUsageWarning(node), true);
  // Plenty of free space and no pressure conclusion means no reminder.
  node.status.storage = {
    capacityBytes: 1000,
    usedBytes: 100,
    availableBytes: 900,
  };
  assert.equal(isDiskUsageWarning(node), false);
  // The controller conclusion still wins on its own.
  node.status.conditions[0].status = "True";
  assert.equal(isDiskUsageWarning(node), true);
});

test("keeps disk usage below one hundred percent while space remains", () => {
  const usage = getNodeDiskUsage({
    metadata: { name: "nearly-full" },
    spec: {},
    status: {
      storage: {
        capacityBytes: 3838880616448,
        usedBytes: 3827780616448,
        availableBytes: 11100000000,
      },
    },
  });
  assert.equal(usage?.percent, 99);
});

test("uses available bytes as the source of truth for disk percentage", () => {
  const usage = getNodeDiskUsage({
    metadata: { name: "inconsistent-stats" },
    spec: {},
    status: {
      storage: {
        capacityBytes: 1000,
        usedBytes: 1000,
        availableBytes: 100,
      },
    },
  });
  assert.equal(usage?.percent, 90);
});

test("shows one hundred percent only when no disk space remains", () => {
  const usage = getNodeDiskUsage({
    metadata: { name: "full" },
    spec: {},
    status: {
      storage: {
        capacityBytes: 1000,
        usedBytes: 1000,
        availableBytes: 0,
      },
    },
  });
  assert.equal(usage?.percent, 100);
});

test("warns whenever kubelet reports disk pressure", () => {
  const node = {
    metadata: { name: "disk-pressure" },
    spec: {},
    status: {
      diskPressure: true,
      storage: {
        capacityBytes: 1000,
        usedBytes: 100,
        availableBytes: 900,
      },
    },
  };
  assert.equal(isDiskUsageWarning(node), true);
});

test("prefers a positive modeled device resource over zero-capacity keys", () => {
  const capacity = {
    "rlinf.io/device": "0",
    "rlinf.io/device-franka": "1",
    "rlinf.io/device-macvlan": "0",
  };
  assert.equal(
    selectDeviceResourceKey(capacity, capacity),
    "rlinf.io/device-franka",
  );
});

test("uses the positive generic device resource only as a fallback", () => {
  assert.equal(
    selectDeviceResourceKey(
      { "rlinf.io/device": "1", "rlinf.io/device-franka": "0" },
      { "rlinf.io/device": "1", "rlinf.io/device-franka": "0" },
    ),
    "rlinf.io/device",
  );
});

test("shows GPU and embodied device resources together on an edge node", () => {
  const summary = getNodeResourceSummary(
    {
      metadata: {
        name: "hybrid-edge",
        labels: { "rlark.io/node-category": "edge" },
        annotations: {
          "rlark.io/gpu-model": "NVIDIA RTX 4090",
          "rlark.io/device-model": "Franka",
        },
      },
      spec: {},
      status: {
        capacity: { "nvidia.com/gpu": "2", "rlinf.io/device-franka": "1" },
        allocatable: {
          "nvidia.com/gpu": "2",
          "rlinf.io/device-franka": "1",
        },
        used: { "nvidia.com/gpu": "1", "rlinf.io/device-franka": "0" },
      },
    },
    true,
  );

  assert.deepEqual(
    summary.lines.map(({ kind, primary, secondary }) => ({
      kind,
      primary,
      secondary,
    })),
    [
      { kind: "gpu", primary: "1 / 2 GPU", secondary: "NVIDIA RTX 4090" },
      { kind: "device", primary: "1 / 1 设备", secondary: "Franka" },
    ],
  );
});

test("prefers annotation models over legacy observed labels", () => {
  const summary = getNodeResourceSummary(
    {
      metadata: {
        name: "migrated",
        annotations: {
          "rlark.io/gpu-model": "A100",
          "rlark.io/device-model": "Unitree G1",
        },
      },
      spec: {},
      status: {
        capacity: {
          "nvidia.com/gpu": "1",
          "rlinf.io/device-unitree": "1",
        },
        allocatable: {
          "nvidia.com/gpu": "1",
          "rlinf.io/device-unitree": "1",
        },
        used: { "nvidia.com/gpu": "0", "rlinf.io/device-unitree": "0" },
        observedNodeLabels: {
          "rlark.io/gpu-model": "legacy-gpu",
          "rlark.io/device-model": "legacy-device",
        },
      },
    },
    true,
  );

  assert.deepEqual(
    summary.lines.map(({ kind, secondary }) => ({ kind, secondary })),
    [
      { kind: "gpu", secondary: "A100" },
      { kind: "device", secondary: "Unitree G1" },
    ],
  );
});

test("does not fabricate capacity from a configured model", () => {
  const summary = getNodeResourceSummary(
    {
      metadata: {
        name: "metadata-only",
        annotations: { "rlark.io/gpu-model": "NVIDIA RTX 4090" },
      },
      spec: {},
    },
    true,
  );
  assert.deepEqual(summary.lines, []);
  assert.equal(summary.primary, "无设备");
});

test("marks a GPU resource without a configured model as unlabeled", () => {
  const summary = getNodeResourceSummary(
    {
      metadata: { name: "unlabeled-gpu" },
      spec: {},
      status: {
        capacity: { "nvidia.com/gpu": "1" },
        allocatable: { "nvidia.com/gpu": "1" },
      },
    },
    true,
  );
  assert.equal(summary.lines[0].label, "未标注");
  assert.equal(summary.lines[0].amount, "1 / 1 GPU");
});

test("includes other extended device resources", () => {
  const summary = getNodeResourceSummary(
    {
      metadata: { name: "fpga-node" },
      spec: {},
      status: {
        capacity: { "example.com/fpga": "4", cpu: "16" },
        allocatable: { "example.com/fpga": "3", cpu: "15" },
        used: { "example.com/fpga": "1" },
      },
    },
    true,
  );
  assert.equal(summary.lines.length, 1);
  assert.equal(summary.lines[0].kind, "other");
  assert.equal(summary.lines[0].label, "fpga");
  assert.equal(summary.lines[0].amount, "2 / 4 设备");
});

test("ignores virtual quota and derived GPU resources", () => {
  const summary = getNodeResourceSummary(
    {
      metadata: { name: "quota-node" },
      spec: {},
      status: {
        capacity: {
          "rlark.io/aicoder": "60",
          "rlark.io/vcpu": "64",
          "rlark.io/vmem": "503",
          "rlark.io/spot-gpu": "8",
          "rlark.io/share-gpu-3": "3",
        },
      },
    },
    true,
  );
  assert.deepEqual(summary.lines, []);
  assert.equal(summary.primary, "无设备");
});
