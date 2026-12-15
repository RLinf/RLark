import type { CRDNode } from "../types";
import { getNodeAllLabels } from "./nodeVisibility.js";

export type NodeResourceLine = {
  key: string;
  kind: "gpu" | "device" | "other";
  label: string;
  amount: string;
  primary: string;
  secondary: string;
};

function resourceNumber(value?: string): number {
  const parsed = Number.parseFloat(value ?? "0");
  return Number.isFinite(parsed) ? parsed : 0;
}

export function selectDeviceResourceKey(
  capacity: Record<string, string>,
  allocatable: Record<string, string>,
): string | undefined {
  return Array.from(
    new Set([...Object.keys(capacity), ...Object.keys(allocatable)]),
  )
    .filter(
      (key) =>
        (key === "rlinf.io/device" || key.startsWith("rlinf.io/device-")) &&
        resourceNumber(capacity[key] ?? allocatable[key]) > 0,
    )
    .sort((left, right) => {
      const leftGeneric = left === "rlinf.io/device";
      const rightGeneric = right === "rlinf.io/device";
      if (leftGeneric !== rightGeneric) return leftGeneric ? 1 : -1;
      return left.localeCompare(right);
    })[0];
}

function formatResourceNumber(value: number): string {
  return Number.isInteger(value) ? String(value) : value.toFixed(1);
}

// nodeLabelValue prefers the administrator annotation and falls back to legacy
// values on observedNodeLabels. metadata.labels is deliberately skipped because
// RLark does not mirror the data-plane label set there.
function nodeLabelValue(node: CRDNode, key: string): string {
  const labels = getNodeAllLabels(node);
  return node.metadata.annotations?.[key] ?? labels[key] ?? "";
}

function isOtherDeviceResourceKey(key: string): boolean {
  if (!key.includes("/") || /(^|[./-])gpu($|[./-])/i.test(key)) return false;
  return /(^|[./-])(camera|fpga|hca|infiniband|npu|rdma|robot|tpu)($|[./-])/i.test(
    key,
  );
}

export function getGPUResourceKey(node: CRDNode): string {
  const resources = [
    node.status?.capacity ?? {},
    node.status?.allocatable ?? {},
    node.status?.used ?? {},
  ];
  if (resources.some((values) => "nvidia.com/gpu" in values)) {
    return "nvidia.com/gpu";
  }
  const keys = resources.flatMap(Object.keys);
  return (
    keys.find((key) => /\/gpu$/i.test(key)) ??
    keys.find(
      (key) =>
        /(^|[./-])gpu($|[./-])/i.test(key) &&
        !/(^|[./-])(share|spot|virtual|v)-?gpu($|[./-])/i.test(key) &&
        !/(^|[./-])gpu-?(core|mem|memory)($|[./-])/i.test(key),
    ) ??
    "nvidia.com/gpu"
  );
}

export function parseResourceQuantity(
  key: string,
  raw?: string,
): number | null {
  if (!raw) return null;
  const match = raw.trim().match(/^([+-]?(?:\d+(?:\.\d+)?|\.\d+))([a-zA-Z]*)$/);
  if (!match) return null;
  const value = Number.parseFloat(match[1]);
  if (!Number.isFinite(value)) return null;
  const suffix = match[2];
  if (key === "cpu") {
    const factors: Record<string, number> = { n: 1e-9, u: 1e-6, m: 1e-3 };
    return value * (factors[suffix] ?? 1);
  }
  if (key === "memory" || key === "ephemeral-storage") {
    const factors: Record<string, number> = {
      Ki: 1024,
      Mi: 1024 ** 2,
      Gi: 1024 ** 3,
      Ti: 1024 ** 4,
      K: 1000,
      M: 1000 ** 2,
      G: 1000 ** 3,
      T: 1000 ** 4,
    };
    return value * (factors[suffix] ?? 1);
  }
  return value;
}

export function formatResourceQuantity(
  key: string,
  raw: string | undefined,
  zh: boolean,
): string {
  const value = parseResourceQuantity(key, raw);
  if (value === null) return "—";
  if (key === "memory" || key === "ephemeral-storage") {
    const gib = value / 1024 ** 3;
    return `${gib >= 100 ? gib.toFixed(0) : gib.toFixed(1)} GiB`;
  }
  if (key === "cpu")
    return `${formatResourceNumber(value)} ${zh ? "核" : "cores"}`;
  return formatResourceNumber(value);
}

export function getResourceUsagePercent(
  key: string,
  used?: string,
  total?: string,
): number | null {
  const totalValue = parseResourceQuantity(key, total);
  if (totalValue === null || totalValue <= 0) return null;
  if (!used) return 0;
  if (used.endsWith("%")) {
    const percent = Number.parseFloat(used);
    return Number.isFinite(percent)
      ? Math.min(100, Math.max(0, Math.round(percent)))
      : null;
  }
  const usedValue = parseResourceQuantity(key, used);
  return usedValue === null
    ? null
    : Math.min(100, Math.max(0, Math.round((usedValue / totalValue) * 100)));
}

export function getNodeDiskUsage(node: CRDNode): {
  capacityBytes: number;
  usedBytes: number;
  availableBytes: number;
  percent: number;
} | null {
  const storage = node.status?.storage;
  const capacityBytes = storage?.capacityBytes;
  const availableBytes = storage?.availableBytes;
  if (
    capacityBytes === undefined ||
    availableBytes === undefined ||
    capacityBytes <= 0
  ) {
    return null;
  }
  const usedBytes = Math.min(
    capacityBytes,
    Math.max(0, storage?.usedBytes ?? capacityBytes - availableBytes),
  );
  const normalizedAvailableBytes = Math.min(
    capacityBytes,
    Math.max(0, availableBytes),
  );
  const rawPercent =
    ((capacityBytes - normalizedAvailableBytes) / capacityBytes) * 100;
  return {
    capacityBytes,
    usedBytes,
    availableBytes: normalizedAvailableBytes,
    percent:
      normalizedAvailableBytes > 0
        ? Math.min(99, Math.max(0, Math.floor(rawPercent)))
        : 100,
  };
}

// 磁盘空间提醒的展示阈值。该提醒只用于界面提示，不是调度输入，也不用于推导
// ResourcePressure：节点是否可调度仍然只取决于控制器结论。
export const DISK_USAGE_WARNING_PERCENT = 90;

export function isDiskUsageWarning(node: CRDNode): boolean {
  // ResourcePressure 是控制器结论，为 True 时直接提醒。
  const pressure = node.status?.conditions?.find(
    (condition) => condition.type === "ResourcePressure",
  );
  if (pressure?.status === "True") return true;
  if (node.status?.diskPressure === true) return true;
  // 控制器结论为 False/Unknown 时仍要看 Agent 上报的磁盘监控采样。kubelet 的
  // DiskPressure 有自己的驱逐阈值，在它触发之前磁盘就可能接近用满，此时所有
  // 展示磁盘提醒的位置必须得到一致的结论，否则同一个节点会在节点详情页提醒、
  // 在任务详情页静默。
  const percent = getNodeDiskUsage(node)?.percent;
  return percent !== undefined && percent >= DISK_USAGE_WARNING_PERCENT;
}

export function getNodeResourceSummary(
  node: CRDNode,
  zh: boolean,
): { primary: string; secondary: string; lines: NodeResourceLine[] } {
  // Capacity is inventory, allocatable is scheduler-declared capacity, and used
  // is scheduled Pod requests. Do not treat storage monitoring data as either.
  const capacity = node.status?.capacity ?? node.status?.allocatable ?? {};
  const allocatable = node.status?.allocatable ?? capacity;
  const used = node.status?.used ?? {};
  const lines: NodeResourceLine[] = [];

  const gpuKey = getGPUResourceKey(node);
  const gpuTotal = resourceNumber(capacity[gpuKey] ?? allocatable[gpuKey]);
  if (gpuTotal > 0) {
    const allocatableGPU = resourceNumber(
      allocatable[gpuKey] ?? capacity[gpuKey],
    );
    const available = Math.max(
      0,
      allocatableGPU - resourceNumber(used[gpuKey]),
    );
    const label =
      nodeLabelValue(node, "rlark.io/gpu-model") ||
      nodeLabelValue(node, "rlark.io/model") ||
      (zh ? "未标注" : "Unlabeled");
    const amount = `${formatResourceNumber(available)} / ${formatResourceNumber(gpuTotal)} GPU`;
    lines.push({
      key: gpuKey,
      kind: "gpu",
      label,
      amount,
      primary: amount,
      secondary: label,
    });
  }

  const deviceKeys = Array.from(
    new Set([
      ...Object.keys(capacity),
      ...Object.keys(allocatable),
      ...Object.keys(used),
    ]),
  ).filter(
    (key) => key === "rlinf.io/device" || key.startsWith("rlinf.io/device-"),
  );
  const deviceTotal = deviceKeys.reduce(
    (sum, key) => sum + resourceNumber(capacity[key] ?? allocatable[key]),
    0,
  );
  if (deviceTotal > 0) {
    const available = deviceKeys.reduce(
      (sum, key) =>
        sum +
        Math.max(
          0,
          resourceNumber(allocatable[key] ?? capacity[key]) -
            resourceNumber(used[key]),
        ),
      0,
    );
    const resourceModels = deviceKeys
      .map((key) => key.replace(/^rlinf\.io\/device-?/, ""))
      .filter(Boolean);
    const label =
      nodeLabelValue(node, "rlark.io/device-model") ||
      nodeLabelValue(node, "rlark.io/model") ||
      resourceModels.join(" / ") ||
      (zh ? "未标注" : "Unlabeled");
    const amount = `${formatResourceNumber(available)} / ${formatResourceNumber(deviceTotal)} ${zh ? "设备" : "devices"}`;
    lines.push({
      key: "rlinf.io/device",
      kind: "device",
      label,
      amount,
      primary: amount,
      secondary: label,
    });
  }

  const allResourceKeys = Array.from(
    new Set([
      ...Object.keys(capacity),
      ...Object.keys(allocatable),
      ...Object.keys(used),
    ]),
  );
  const otherDeviceKeys = allResourceKeys.filter(
    (key) =>
      isOtherDeviceResourceKey(key) &&
      key !== gpuKey &&
      !deviceKeys.includes(key) &&
      resourceNumber(capacity[key] ?? allocatable[key]) > 0,
  );
  otherDeviceKeys.forEach((key) => {
    const total = resourceNumber(capacity[key] ?? allocatable[key]);
    const available = Math.max(
      0,
      resourceNumber(allocatable[key] ?? capacity[key]) -
        resourceNumber(used[key]),
    );
    const label = key.split("/").pop() || key;
    const amount = `${formatResourceNumber(available)} / ${formatResourceNumber(total)} ${zh ? "设备" : "devices"}`;
    lines.push({
      key,
      kind: "other",
      label,
      amount,
      primary: amount,
      secondary: label,
    });
  });

  return {
    primary:
      lines[0]?.primary ??
      ((node.spec.runtime?.type === "Docker" ||
        node.spec.runtime?.type === "Raw") &&
      node.status?.capacity === undefined &&
      node.status?.allocatable === undefined
        ? zh
          ? "设备信息未上报"
          : "Device inventory not reported"
        : zh
          ? "无设备"
          : "No devices"),
    secondary: lines.map((line) => line.secondary).join(" / ") || "—",
    lines,
  };
}
