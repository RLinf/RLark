import type { CRDNodeLite, RoleResource } from "../types";
import { nodeAvailabilityState } from "./nodeState.js";
import { getGPUResourceKey } from "./nodeResources.js";
import { parseNodeSelectorStr, selectorToStr } from "./job.js";
import {
  availableResource,
  type ReclaimableResources,
} from "./resourceAvailability.js";

export const PLACEMENT_DEVICE_ANNOTATION = "rlark.io/placement-device-resource";

export function isEmbodiedDevice(name: string): boolean {
  return (
    name === "rlinf.io/device" ||
    /^rlinf\.io\/device-[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(name)
  );
}

export function placementDevice(
  resource: Pick<RoleResource, "devices" | "gpu" | "placementDevice">,
): string {
  return (
    resource.placementDevice ??
    (Number(resource.gpu) > 0 ? "" : (resource.devices[0]?.name ?? ""))
  );
}

export function mergePlacementDevices(
  current: RoleResource["devices"],
  next: RoleResource["devices"],
  previousKey: string,
): RoleResource["devices"] {
  return [
    ...next,
    ...current.filter(
      (device) =>
        device.name !== previousKey &&
        !next.some((item) => item.name === device.name),
    ),
  ];
}

export function deviceRequestError(
  devices: RoleResource["devices"],
  primaryKey = "",
): string | undefined {
  const names = new Set<string>();
  for (const device of devices) {
    if (!isEmbodiedDevice(device.name)) return "name";
    if (names.has(device.name)) return "duplicate";
    names.add(device.name);
    if (
      !/^\d+$/.test(device.quantity) ||
      !Number.isSafeInteger(Number(device.quantity)) ||
      Number(device.quantity) < (device.name === primaryKey ? 0 : 1)
    )
      return "quantity";
  }
}

export function deviceResourceOptions(
  nodes: CRDNodeLite[],
  cluster: string,
  reclaimable: ReclaimableResources = {},
) {
  const options = new Map<
    string,
    {
      name: string;
      available: number;
      total: number;
      nodes: Array<{ name: string; available: number; total: number }>;
    }
  >();
  for (const node of nodes.filter(
    (item) => item.metadata.namespace === cluster,
  )) {
    const nodeKey = `${node.metadata.namespace ?? ""}/${node.metadata.name}`;
    for (const name of Object.keys(node.status?.allocatable ?? {}).filter(
      isEmbodiedDevice,
    )) {
      const total = Number(
        node.status?.capacity?.[name] ?? node.status?.allocatable?.[name] ?? 0,
      );
      const available = availableResource(
        node.status?.allocatable?.[name],
        node.status?.used?.[name],
        reclaimable[nodeKey]?.[name],
      );
      const option = options.get(name) ?? {
        name,
        available: 0,
        total: 0,
        nodes: [],
      };
      option.available += available;
      option.total += total;
      option.nodes.push({ name: node.metadata.name, available, total });
      options.set(name, option);
    }
  }
  return Array.from(options.values()).sort((a, b) =>
    a.name.localeCompare(b.name),
  );
}

// Candidates already belong to the chosen resource pool and cluster.
export function automaticDeviceSelection(
  nodes: CRDNodeLite[],
  mode: "model" | "manual",
  replicas: number,
  gpu: string,
  reclaimable: ReclaimableResources = {},
  preferred = "",
): { name: string; nodes: CRDNodeLite[] } | undefined {
  const unique = Array.from(
    new Map(
      nodes.map((node) => [
        `${node.metadata.namespace ?? ""}/${node.metadata.name}`,
        node,
      ]),
    ).values(),
  );
  if (replicas < 1 || unique.length < replicas) return;
  const eligible = unique.filter((node) => {
    if (nodeAvailabilityState(node).kind === "unavailable") return false;
    const key = getGPUResourceKey(
      node as Parameters<typeof getGPUResourceKey>[0],
    );
    const reclaimed =
      reclaimable[`${node.metadata.namespace ?? ""}/${node.metadata.name}`] ??
      {};
    return (
      Number(gpu) <= 0 ||
      availableResource(
        node.status?.allocatable?.[key],
        node.status?.used?.[key],
        reclaimed[key],
      ) >= Number(gpu)
    );
  });
  if (mode === "manual" && eligible.length !== unique.length) return;
  const groups = new Map<string, CRDNodeLite[]>();
  for (const node of eligible) {
    const reclaimed =
      reclaimable[`${node.metadata.namespace ?? ""}/${node.metadata.name}`] ??
      {};
    for (const name of Object.keys(node.status?.allocatable ?? {}).filter(
      isEmbodiedDevice,
    )) {
      if (preferred && name !== preferred) continue;
      if (
        availableResource(
          node.status?.allocatable?.[name],
          node.status?.used?.[name],
          reclaimed[name],
        ) < 1
      )
        continue;
      const group = groups.get(name) ?? [];
      group.push(node);
      groups.set(name, group);
    }
  }
  const selected = Array.from(groups)
    .filter(([, group]) =>
      mode === "manual"
        ? group.length === unique.length
        : group.length >= replicas,
    )
    .sort(
      ([left, a], [right, b]) =>
        b.length - a.length || left.localeCompare(right),
    )[0];
  return selected ? { name: selected[0], nodes: selected[1] } : undefined;
}

export function applyDevicePlacement(
  current: RoleResource,
  placement: Pick<
    RoleResource,
    "nodeSelector" | "replicas" | "gpu" | "devices"
  >,
  mode: "model" | "manual",
  nodes: CRDNodeLite[],
  reclaimable: ReclaimableResources = {},
): RoleResource {
  const next = { ...current, ...placement };
  if (current.deviceSelectionEdited) {
    return {
      ...next,
      devices: current.devices,
      placementDevice: current.placementDevice ?? placementDevice(current),
      automaticDevice: undefined,
    };
  }
  const manualDevices = current.devices.filter(
    (device) =>
      device.name !== current.automaticDevice &&
      device.name !== placementDevice(current),
  );
  if (manualDevices.length > 0)
    return {
      ...next,
      devices: current.devices,
      automaticDevice: current.automaticDevice,
      placementDevice: current.placementDevice ?? placementDevice(current),
    };
  const selector = parseNodeSelectorStr(placement.nodeSelector);
  const names = (selector["kubernetes.io/hostname"] ?? "")
    .split(",")
    .filter(Boolean);
  const candidates = nodes.filter(
    (node) =>
      node.metadata.namespace === current.cluster &&
      names.includes(node.metadata.name),
  );
  const suggestion =
    names.length > 0 && candidates.length === new Set(names).size
      ? automaticDeviceSelection(
          candidates,
          mode,
          placement.replicas,
          placement.gpu,
          reclaimable,
          placement.devices[0]?.name,
        )
      : undefined;
  const devices = suggestion ? [{ name: suggestion.name, quantity: "1" }] : [];
  return {
    ...next,
    nodeSelector:
      suggestion && mode === "model"
        ? selectorToStr({
            ...selector,
            "kubernetes.io/hostname": suggestion.nodes
              .map((node) => node.metadata.name)
              .join(","),
          })
        : placement.nodeSelector,
    devices,
    placementDevice:
      suggestion && placement.devices[0]?.name === suggestion.name
        ? suggestion.name
        : "",
    automaticDevice: suggestion?.name,
  };
}
