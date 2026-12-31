import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from "react";
import { Check, CircleAlert, MapPin } from "lucide-react";
import type { CRDNodeLite } from "../types";
import {
  nodeAvailabilityReasonText,
  nodeAvailabilityState,
  nodeReasonLabel,
  nodeStateLabel,
} from "../utils/nodeState";
import {
  getGPUResourceKey,
  getNodeGPUModel,
  getNodeLocation,
} from "../utils/nodes";
import { parseNodeSelectorStr, selectorToStr } from "../utils/job";
import {
  availableResource,
  type ReclaimableResources,
} from "../utils/resourceAvailability";

type Mode = "model" | "manual";
type ResourceKind = "gpu" | "device" | "compute";

// 型号缺失时用占位标识参与分组，展示时再按语言翻译，避免把中文写进数据层。
const UNLABELED_GPU = "__unlabeled_gpu__";
const unlabeledGPULabel = (zh: boolean) =>
  zh ? "未标注 GPU" : "Unlabeled GPU";
const deviceResourceLabel = (key: string, zh: boolean) =>
  key === "rlinf.io/device" ? (zh ? "端侧设备" : "Edge device") : key;

type NodeResource = {
  node: CRDNodeLite;
  kind: ResourceKind;
  model: string;
  resourceKey: string;
  total: number;
  free: number;
  configured: boolean;
};

type ResourceOption = {
  id: string;
  kind: ResourceKind;
  model: string;
  resources: NodeResource[];
  totalDevices: number;
  freeDevices: number;
  totalNodes: number;
  availableNodes: number;
};

// Placement eligibility comes from the controller-written Schedulable
// condition. Service-degraded nodes remain eligible because the Node
// Controller does not treat Degraded as a placement blocker.
const isAvailable = (resource: NodeResource) =>
  nodeAvailabilityState(resource.node).kind !== "unavailable";

// Manual selection uses the same backend-owned eligibility so a node offered
// here is never filtered out later by the Job scheduler.
const isSelectable = isAvailable;

const quantity = (value?: string) => {
  const parsed = Number.parseFloat(value ?? "0");
  return Number.isFinite(parsed) ? parsed : 0;
};

const requestedResourceAmount = (gpu: string, device?: string) => {
  if (Number(gpu) <= 0 && device !== undefined) return 1;
  const parsed = Number.parseInt(gpu, 10);
  return Number.isFinite(parsed) ? Math.max(0, parsed) : 1;
};

function nodeResources(
  node: CRDNodeLite,
  reclaimableResources: ReclaimableResources,
): NodeResource[] {
  const fullNode = node as Parameters<typeof getGPUResourceKey>[0];
  const capacity = node.status?.capacity ?? node.status?.allocatable ?? {};
  const allocatable = node.status?.allocatable ?? capacity;
  const used = node.status?.used ?? {};
  const nodeKey = `${node.metadata.namespace ?? ""}/${node.metadata.name}`;
  const reclaimable = reclaimableResources[nodeKey] ?? {};
  const gpuKey = getGPUResourceKey(fullNode);
  const gpuTotal = quantity(capacity[gpuKey] ?? allocatable[gpuKey]);
  const resources: NodeResource[] = [];
  if (gpuTotal > 0) {
    resources.push({
      node,
      kind: "gpu",
      model: getNodeGPUModel(fullNode) || UNLABELED_GPU,
      resourceKey: gpuKey,
      total: gpuTotal,
      free: availableResource(
        allocatable[gpuKey],
        used[gpuKey],
        reclaimable[gpuKey],
      ),
      configured: true,
    });
  }

  const deviceKeys = Array.from(
    new Set([...Object.keys(capacity), ...Object.keys(allocatable)]),
  )
    .filter(
      (key) =>
        (key === "rlinf.io/device" || key.startsWith("rlinf.io/device-")) &&
        quantity(capacity[key] ?? allocatable[key]) > 0,
    )
    .sort();
  for (const deviceKey of deviceKeys) {
    resources.push({
      node,
      kind: "device",
      model: deviceKey,
      resourceKey: deviceKey,
      total: quantity(capacity[deviceKey] ?? allocatable[deviceKey]),
      free: availableResource(
        allocatable[deviceKey],
        used[deviceKey],
        reclaimable[deviceKey],
      ),
      configured: true,
    });
  }
  if (resources.length === 0) {
    resources.push({
      node,
      kind: "device",
      model: "__undiscovered_device__",
      resourceKey: "",
      total: 0,
      free: 0,
      configured: false,
    });
  }
  return resources;
}

// 整数输入框：编辑期间保留用户的原始输入（包括空字符串），失焦后再归一化
// 回受控数值。直接用 value={number} + Number(event.target.value) 的写法会在
// 用户按删除键清空最后一位时立刻把 "" 解析成 min 并写回，导致输入框永远无法
// 清空（只能变成 0/1），并且在 "0" 这类前缀输入时让 DOM 与 state 失去同步
// （输入框残留 "01"）。
function IntegerField({
  value,
  min,
  disabled,
  onCommit,
}: {
  value: number;
  min: number;
  disabled?: boolean;
  onCommit: (next: number) => void;
}) {
  const [draft, setDraft] = useState<string | null>(null);
  return (
    <input
      type="number"
      min={min}
      disabled={disabled}
      value={draft ?? String(value)}
      onChange={(event) => {
        const raw = event.target.value;
        setDraft(raw);
        const parsed = Number(raw);
        onCommit(
          raw.trim() === "" || !Number.isFinite(parsed)
            ? min
            : Math.max(min, Math.trunc(parsed)),
        );
      }}
      onBlur={() => setDraft(null)}
    />
  );
}

export function ResourcePlacementPicker({
  zh,
  cluster,
  nodes,
  loading,
  reclaimableResources = {},
  nodeSelector,
  placementMode,
  replicas,
  gpu,
  devices,
  usingDevices = devices.length > 0,
  onChange,
  onPlacementModeChange,
}: {
  zh: boolean;
  cluster: string;
  nodes: CRDNodeLite[];
  loading: boolean;
  reclaimableResources?: ReclaimableResources;
  nodeSelector: string;
  placementMode?: Mode;
  replicas: number;
  gpu: string;
  devices: Array<{ name: string; quantity: string }>;
  usingDevices?: boolean;
  onChange: (
    next: {
      nodeSelector: string;
      replicas: number;
      gpu: string;
      devices: Array<{ name: string; quantity: string }>;
    },
    mode: Mode,
  ) => void;
  onPlacementModeChange?: (mode: Mode) => void;
}) {
  const pickerId = useId();
  const [mode, setMode] = useState<Mode>(placementMode ?? "manual");
  const [selectedOptionId, setSelectedOptionId] = useState("");
  const [resourceAmount, setResourceAmount] = useState(() =>
    requestedResourceAmount(gpu, devices[0]?.quantity),
  );
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [showUnavailable, setShowUnavailable] = useState(false);
  const initializedRef = useRef(false);
  const skipInitialCommitRef = useRef(false);
  const previousClusterRef = useRef(cluster);
  const gridRef = useRef<HTMLDivElement>(null);
  const dragStartRef = useRef<{
    x: number;
    y: number;
    initial: Set<string>;
    targetName: string | null;
  } | null>(null);
  const pendingSelectionRef = useRef<Set<string> | null>(null);
  const [selectionBox, setSelectionBox] = useState<{
    left: number;
    top: number;
    width: number;
    height: number;
  } | null>(null);
  const externalDeviceAmount = devices[0]?.quantity;

  useEffect(() => {
    const nextAmount = selectedOptionId.startsWith("device:")
      ? selectedOptionId === "device:__undiscovered_device__"
        ? 0
        : 1
      : requestedResourceAmount(gpu);
    setResourceAmount(nextAmount);
  }, [externalDeviceAmount, gpu, selectedOptionId]);

  const resources = useMemo(
    () =>
      nodes
        .filter((node) => node.metadata.namespace === cluster)
        .flatMap((node) => nodeResources(node, reclaimableResources)),
    [cluster, nodes, reclaimableResources],
  );
  const resourceOptions = useMemo<ResourceOption[]>(() => {
    const groups = new Map<string, NodeResource[]>();
    resources.forEach((resource) => {
      const id = `${resource.kind}:${resource.model}`;
      const group = groups.get(id) ?? [];
      group.push(resource);
      groups.set(id, group);
    });
    return Array.from(groups, ([id, groupedResources]) => ({
      id,
      kind: groupedResources[0].kind,
      model: groupedResources[0].model,
      resources: groupedResources,
      totalDevices: groupedResources.reduce(
        (sum, resource) => sum + resource.total,
        0,
      ),
      freeDevices: groupedResources
        .filter(isAvailable)
        .reduce((sum, resource) => sum + resource.free, 0),
      totalNodes: groupedResources.length,
      availableNodes: groupedResources.filter(
        (resource) =>
          isAvailable(resource) && (!resource.configured || resource.free > 0),
      ).length,
    })).sort((left, right) => {
      const order: Record<ResourceKind, number> = {
        gpu: 0,
        device: 1,
        compute: 2,
      };
      if (left.kind !== right.kind) return order[left.kind] - order[right.kind];
      return left.model.localeCompare(right.model);
    });
  }, [resources]);

  useEffect(() => {
    if (previousClusterRef.current === cluster) return;
    previousClusterRef.current = cluster;
    initializedRef.current = false;
    setSelectedOptionId("");
    setSelected(new Set());
  }, [cluster]);

  useEffect(() => {
    if (initializedRef.current || resourceOptions.length === 0) return;

    const selector = parseNodeSelectorStr(nodeSelector);
    const selectedNames = new Set(
      (selector["kubernetes.io/hostname"] ?? "")
        .split(",")
        .map((name) => name.trim())
        .filter(Boolean),
    );
    const requestedDevice = devices[0]?.name;
    const requestedGpu = quantity(gpu) > 0;
    const matchingOption =
      resourceOptions.find((option) => requestedGpu && option.kind === "gpu") ??
      resourceOptions.find(
        (option) =>
          requestedDevice &&
          option.kind === "device" &&
          option.resources.some(
            (resource) => resource.resourceKey === requestedDevice,
          ),
      ) ??
      resourceOptions.find((option) =>
        option.resources.some((resource) =>
          selectedNames.has(resource.node.metadata.name),
        ),
      ) ??
      resourceOptions[0];

    setSelectedOptionId(matchingOption.id);
    const matchingNames = matchingOption.resources
      .filter(
        (resource) =>
          isAvailable(resource) &&
          (!resource.configured || resource.free >= resourceAmount),
      )
      .map((resource) => resource.node.metadata.name);
    // 「自动选择」与「指定节点」写出的 nodeSelector 完全相同，CR 无法区分两者，
    // 所以调度方式必须以任务上持久化的 placementMode 为准。只有没有这条记录的
    // 历史任务才退回推断，而推断本身是有歧义的：选中节点恰好等于当前全部可用
    // 节点时无法判断用户当初是手选了全部，还是让系统自动选。
    const restoresAutomaticMode =
      selectedNames.size > 0 &&
      matchingNames.length > 0 &&
      matchingNames.every((name) => selectedNames.has(name)) &&
      selectedNames.size === matchingNames.length;
    const restoredMode =
      placementMode ?? (restoresAutomaticMode ? "model" : "manual");
    setMode(restoredMode);
    onPlacementModeChange?.(restoredMode);
    // 指定节点时必须回填已选节点。这一步不能被「选中集合为空」挡住：节点可能
    // 已被裁剪或下线，此时仍要保留用户选择的调度方式。
    if (restoredMode === "manual") {
      setSelected(
        new Set(matchingNames.filter((name) => selectedNames.has(name))),
      );
    }
    if (matchingOption.resources.every((resource) => !resource.configured)) {
      setResourceAmount(0);
    }
    skipInitialCommitRef.current = true;
    initializedRef.current = true;
  }, [
    devices,
    gpu,
    nodeSelector,
    placementMode,
    resourceAmount,
    resourceOptions,
  ]);

  const selectedOption = resourceOptions.find(
    (option) => option.id === selectedOptionId,
  );
  const kind = selectedOption?.kind ?? "compute";
  const model = selectedOption?.model ?? "";
  const displayModel =
    model === UNLABELED_GPU
      ? unlabeledGPULabel(zh)
      : model === "__undiscovered_device__"
        ? zh
          ? "未发现设备"
          : "No device discovered"
        : kind === "device"
          ? deviceResourceLabel(model, zh)
          : model;
  const isUnconfiguredDevice =
    kind === "device" &&
    selectedOption?.resources.every((resource) => !resource.configured);
  const resourceUnit =
    kind === "gpu"
      ? zh
        ? "个 GPU"
        : resourceAmount === 1
          ? "GPU"
          : "GPUs"
      : kind === "device"
        ? zh
          ? "个设备"
          : resourceAmount === 1
            ? "device"
            : "devices"
        : zh
          ? "个计算槽"
          : resourceAmount === 1
            ? "compute slot"
            : "compute slots";
  const candidates = selectedOption?.resources ?? [];
  // 不可用节点默认隐藏；服务降级节点仍可被选择。
  const visibleCandidates = candidates.filter((resource) => {
    if (!isSelectable(resource)) return showUnavailable;
    return !resource.configured || resource.free >= resourceAmount;
  });
  const unavailableCount = candidates.filter(
    (resource) => !isSelectable(resource),
  ).length;
  const placementNames = (
    parseNodeSelectorStr(nodeSelector)["kubernetes.io/hostname"] ?? ""
  )
    .split(",")
    .map((name) => name.trim())
    .filter(Boolean);
  const summaryCandidates =
    mode === "model" && placementNames.length > 0
      ? candidates.filter((resource) =>
          placementNames.includes(resource.node.metadata.name),
        )
      : candidates;
  const free = summaryCandidates
    .filter(isAvailable)
    .reduce((sum, resource) => sum + resource.free, 0);
  const requested = replicas * resourceAmount;
  const eligibleNames = summaryCandidates
    .filter(
      (resource) =>
        isAvailable(resource) &&
        (!resource.configured || resource.free >= resourceAmount),
    )
    .map((resource) => resource.node.metadata.name);

  const commitModel = (nextReplicas: number, nextPerWorker: number) => {
    const names = candidates
      .filter(
        (resource) =>
          isAvailable(resource) &&
          (!resource.configured || resource.free >= nextPerWorker),
      )
      .map((resource) => resource.node.metadata.name);
    onChange(
      {
        nodeSelector: names.length
          ? selectorToStr({ "kubernetes.io/hostname": names.join(",") })
          : "",
        replicas: nextReplicas,
        gpu: kind === "gpu" ? String(nextPerWorker) : "0",
        devices:
          kind === "device" && candidates[0]?.resourceKey
            ? [
                {
                  name: candidates[0].resourceKey,
                  quantity: "1",
                },
              ]
            : [],
      },
      "model",
    );
  };

  useEffect(() => {
    if (!initializedRef.current || !model) return;
    if (skipInitialCommitRef.current) {
      skipInitialCommitRef.current = false;
      return;
    }
    if (mode === "model") {
      commitModel(Math.max(1, replicas), resourceAmount);
    } else {
      onChange(
        {
          nodeSelector: "",
          replicas: 0,
          gpu: kind === "gpu" ? String(resourceAmount) : "0",
          devices:
            kind === "device" && candidates[0]?.resourceKey
              ? [
                  {
                    name: candidates[0].resourceKey,
                    quantity: "1",
                  },
                ]
              : [],
        },
        mode,
      );
    }
    // Rebuild the hostname selector whenever the chosen resource pool changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cluster, selectedOptionId]);

  const chooseResourceOption = (optionId: string) => {
    const option = resourceOptions.find((item) => item.id === optionId);
    const nextAmount = option?.resources.every(
      (resource) => !resource.configured,
    )
      ? 0
      : option?.kind === "device"
        ? 1
        : Math.max(1, resourceAmount);
    setResourceAmount(nextAmount);
    setSelectedOptionId(optionId);
    setSelected(new Set());
  };

  const commitSelection = (next: Set<string>, amount = resourceAmount) => {
    setSelected(next);
    const selectedResources = candidates.filter((item) =>
      next.has(item.node.metadata.name),
    );
    const resourceKey =
      selectedResources[0]?.resourceKey ?? candidates[0]?.resourceKey;
    onChange(
      {
        nodeSelector: next.size
          ? selectorToStr({
              "kubernetes.io/hostname": Array.from(next).join(","),
            })
          : "",
        replicas: next.size,
        gpu: kind === "gpu" ? String(amount) : "0",
        devices:
          kind === "device" && resourceKey
            ? [{ name: resourceKey, quantity: "1" }]
            : [],
      },
      "manual",
    );
  };

  // 改规格不是重新选节点：只剔除空闲量不再满足新规格的节点，其余选择保留。
  // 输入过程中的空值会被归一化成 min，因此中间态不会误伤已选节点。
  const selectionWithin = (amount: number) =>
    new Set(
      candidates
        .filter(
          (resource) =>
            selected.has(resource.node.metadata.name) &&
            (!resource.configured || resource.free >= amount),
        )
        .map((resource) => resource.node.metadata.name),
    );

  const handleSelectionStart = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.button !== 0 || !gridRef.current) return;
    event.preventDefault();
    dragStartRef.current = {
      x: event.clientX,
      y: event.clientY,
      initial: new Set(selected),
      targetName:
        (event.target as HTMLElement).closest<HTMLButtonElement>(
          '.placement-node-card:not([aria-disabled="true"])',
        )?.dataset.nodeName ?? null,
    };
    pendingSelectionRef.current = new Set(selected);
    const gridRect = gridRef.current.getBoundingClientRect();
    setSelectionBox({
      left: event.clientX - gridRect.left,
      top: event.clientY - gridRect.top,
      width: 0,
      height: 0,
    });
  };

  const handleSelectionMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    const start = dragStartRef.current;
    const grid = gridRef.current;
    if (!start || !grid) return;
    if (
      Math.hypot(event.clientX - start.x, event.clientY - start.y) >= 4 &&
      !event.currentTarget.hasPointerCapture(event.pointerId)
    ) {
      event.currentTarget.setPointerCapture(event.pointerId);
    }
    const gridRect = grid.getBoundingClientRect();
    const leftClient = Math.min(start.x, event.clientX);
    const rightClient = Math.max(start.x, event.clientX);
    const topClient = Math.min(start.y, event.clientY);
    const bottomClient = Math.max(start.y, event.clientY);
    setSelectionBox({
      left: leftClient - gridRect.left,
      top: topClient - gridRect.top,
      width: rightClient - leftClient,
      height: bottomClient - topClient,
    });

    const next = new Set(start.initial);
    grid
      .querySelectorAll<HTMLButtonElement>(
        '.placement-node-card:not([aria-disabled="true"])',
      )
      .forEach((card) => {
        const rect = card.getBoundingClientRect();
        const intersects =
          rect.left < rightClient &&
          rect.right > leftClient &&
          rect.top < bottomClient &&
          rect.bottom > topClient;
        if (!intersects) return;
        const name = card.dataset.nodeName;
        if (!name) return;
        if (start.initial.has(name)) next.delete(name);
        else next.add(name);
      });
    pendingSelectionRef.current = next;
  };

  const handleSelectionEnd = (event: ReactPointerEvent<HTMLDivElement>) => {
    const start = dragStartRef.current;
    if (!start) return;
    const moved = Math.hypot(event.clientX - start.x, event.clientY - start.y);
    if (moved < 4) {
      const name = start.targetName;
      if (name) {
        const next = new Set(start.initial);
        if (next.has(name)) next.delete(name);
        else next.add(name);
        commitSelection(next);
      }
    } else if (pendingSelectionRef.current) {
      commitSelection(pendingSelectionRef.current);
    }
    dragStartRef.current = null;
    pendingSelectionRef.current = null;
    setSelectionBox(null);
  };

  return (
    <section className="placement-picker">
      {loading ? (
        <div className="placement-empty">
          {zh ? "正在加载节点资源…" : "Loading resources…"}
        </div>
      ) : resourceOptions.length === 0 ? (
        <div className="placement-empty">
          {zh
            ? "该集群暂无匹配的可调度资源"
            : "No matching schedulable resources"}
        </div>
      ) : (
        <>
          <div className="placement-resource-config">
            <fieldset className="placement-resource-options">
              <legend>
                {zh ? "选择设备规格" : "Select device specification"}
              </legend>
              <div
                className="placement-resource-option-head"
                aria-hidden="true"
              >
                <span>{zh ? "资源类型与型号" : "Resource and model"}</span>
                <span>
                  {zh
                    ? "资源槽位 可用 / 总量"
                    : "Resource slots available / total"}
                </span>
                <span>
                  {zh ? "节点 可用 / 总量" : "Nodes available / total"}
                </span>
              </div>
              {resourceOptions.map((option) => (
                <label
                  key={option.id}
                  className={
                    selectedOptionId === option.id ? "active" : undefined
                  }
                >
                  <input
                    type="radio"
                    name={`${pickerId}-resource-option`}
                    value={option.id}
                    checked={selectedOptionId === option.id}
                    onChange={() => chooseResourceOption(option.id)}
                  />
                  <span className="placement-resource-option-name">
                    <small>
                      {option.model === "__undiscovered_device__"
                        ? zh
                          ? "未分类"
                          : "Unclassified"
                        : option.kind === "gpu"
                          ? "GPU"
                          : option.kind === "device"
                            ? zh
                              ? "端侧设备"
                              : "Edge device"
                            : zh
                              ? "通用计算"
                              : "General compute"}
                    </small>
                    <strong>
                      {option.model === UNLABELED_GPU
                        ? unlabeledGPULabel(zh)
                        : option.model === "__undiscovered_device__"
                          ? zh
                            ? "未发现设备"
                            : "No device discovered"
                          : option.kind === "device"
                            ? deviceResourceLabel(option.model, zh)
                            : option.model}
                    </strong>
                  </span>
                  <span className="placement-resource-option-stat">
                    <strong>{option.freeDevices}</strong>
                    <small>/ {option.totalDevices}</small>
                  </span>
                  <span className="placement-resource-option-stat">
                    <strong>{option.availableNodes}</strong>
                    <small>/ {option.totalNodes}</small>
                  </span>
                </label>
              ))}
            </fieldset>
          </div>

          <div className="placement-plan-controls">
            {kind === "gpu" && (
              <label className="placement-field">
                <span className="placement-field-label">
                  {zh ? "单 Worker GPU 数量" : "GPUs per worker"}
                </span>
                <IntegerField
                  value={resourceAmount}
                  min={0}
                  disabled={isUnconfiguredDevice}
                  onCommit={(nextAmount) => {
                    setResourceAmount(nextAmount);
                    if (mode === "model") {
                      commitModel(Math.max(1, replicas), nextAmount);
                    } else {
                      commitSelection(selectionWithin(nextAmount), nextAmount);
                    }
                  }}
                />
                <small>
                  {zh
                    ? "自动选择和指定节点共用此规格"
                    : "Shared by automatic selection and node selection modes"}
                </small>
              </label>
            )}

            <fieldset className="placement-scheduling-choice">
              <legend>{zh ? "调度方式" : "Scheduling mode"}</legend>
              <div>
                <label className={mode === "model" ? "active" : ""}>
                  <input
                    type="radio"
                    name={`${pickerId}-placement-mode`}
                    checked={mode === "model"}
                    onChange={() => {
                      setMode("model");
                      onPlacementModeChange?.("model");
                      commitModel(
                        Math.max(1, replicas || selected.size),
                        resourceAmount,
                      );
                    }}
                  />
                  <span>{zh ? "自动选择" : "Automatic selection"}</span>
                </label>
                <label className={mode === "manual" ? "active" : ""}>
                  <input
                    type="radio"
                    name={`${pickerId}-placement-mode`}
                    checked={mode === "manual"}
                    onChange={() => {
                      setMode("manual");
                      onPlacementModeChange?.("manual");
                      setSelected(new Set());
                      onChange(
                        {
                          nodeSelector: "",
                          replicas: 0,
                          gpu: kind === "gpu" ? String(resourceAmount) : "0",
                          devices:
                            kind === "device" && candidates[0]?.resourceKey
                              ? [
                                  {
                                    name: candidates[0].resourceKey,
                                    quantity: "1",
                                  },
                                ]
                              : [],
                        },
                        "manual",
                      );
                    }}
                  />
                  <span>{zh ? "指定节点" : "Select nodes"}</span>
                </label>
              </div>
              <small>
                {mode === "model"
                  ? zh
                    ? "平台按规格自动选择可调度节点"
                    : "The platform selects eligible nodes"
                  : zh
                    ? "每个选中节点创建一个 Worker"
                    : "Each selected node creates one Worker"}
              </small>
            </fieldset>

            {mode === "model" ? (
              <label className="placement-field">
                <span className="placement-field-label">
                  {zh ? "Worker 数量" : "Workers"}
                </span>
                <IntegerField
                  value={replicas || 1}
                  min={1}
                  onCommit={(nextReplicas) =>
                    commitModel(nextReplicas, resourceAmount)
                  }
                />
                <small>
                  {zh ? "手动填写需要创建的数量" : "Enter the desired count"}
                </small>
              </label>
            ) : (
              <div className="placement-derived-workers">
                <span className="placement-field-label">
                  {zh ? "Worker 数量" : "Workers"}
                </span>
                <div>
                  <strong>{selected.size}</strong>
                  <small>{zh ? "由已选节点生成" : "From selected nodes"}</small>
                </div>
                <small>
                  {zh ? "在下方点击或框选节点" : "Select nodes below"}
                </small>
              </div>
            )}
          </div>

          {mode === "manual" && (
            <div>
              <div className="placement-node-grid-head">
                <p className="placement-manual-hint">
                  {zh
                    ? isUnconfiguredDevice
                      ? "显示尚未发现 GPU 或端侧设备资源的未分类节点。点击单选，拖拽可批量选择或取消。"
                      : `仅显示空闲数量不少于 ${resourceAmount} ${resourceUnit}${kind === "gpu" ? " " : ""}的节点。点击单选，拖拽可批量选择或取消。`
                    : isUnconfiguredDevice
                      ? "Showing unclassified nodes without discovered GPU or edge-device resources. Click or drag to select."
                      : `Showing nodes with at least ${resourceAmount} ${resourceUnit} available. Click or drag to select and deselect.`}
                </p>
                <label className="placement-node-grid-toggle">
                  <input
                    type="checkbox"
                    checked={showUnavailable}
                    onChange={(event) =>
                      setShowUnavailable(event.target.checked)
                    }
                  />
                  <span>
                    {zh
                      ? `查看不可用节点（${unavailableCount}）`
                      : `Show unavailable nodes (${unavailableCount})`}
                  </span>
                </label>
              </div>
              {visibleCandidates.length === 0 ? (
                <p className="placement-manual-hint">
                  {zh
                    ? "当前规格下没有可选择的可用节点。勾选“查看不可用节点”可查看其余节点及其不可用原因。"
                    : "No selectable nodes match the current spec. Enable “Show unavailable nodes” to inspect the other nodes and their reasons."}
                </p>
              ) : null}
              <div
                className="placement-node-grid"
                ref={gridRef}
                onPointerDown={handleSelectionStart}
                onPointerMove={handleSelectionMove}
                onPointerUp={handleSelectionEnd}
                onPointerCancel={handleSelectionEnd}
              >
                {selectionBox && (
                  <div
                    className="placement-selection-box"
                    style={selectionBox}
                    aria-hidden="true"
                  />
                )}
                {visibleCandidates.map((resource) => {
                  const name = resource.node.metadata.name;
                  const availability = nodeAvailabilityState(resource.node);
                  const disabled = availability.kind === "unavailable";
                  const active = selected.has(name);
                  const location =
                    getNodeLocation(
                      resource.node as Parameters<typeof getNodeLocation>[0],
                    ) || (zh ? "位置未标注" : "Location not set");
                  const statusText = nodeStateLabel(availability.kind, zh);
                  const reasonText = nodeAvailabilityReasonText(
                    availability,
                    zh,
                  );
                  return (
                    <button
                      type="button"
                      key={name}
                      data-node-name={name}
                      aria-disabled={disabled}
                      className={`placement-node-card${active ? " active" : ""}${availability.kind === "unavailable" ? " unavailable" : ""}${availability.kind === "serviceDegraded" ? " degraded" : ""}`}
                      title={reasonText ? `${name} · ${reasonText}` : name}
                    >
                      <div className="placement-node-head">
                        <strong>{name}</strong>
                      </div>
                      <div className="placement-node-meta">
                        <span className="placement-node-location">
                          <MapPin size={12} /> {location}
                        </span>
                        <span className="placement-node-state">
                          <em>{statusText}</em>
                          {availability.reasons.length > 0 && (
                            <>
                              <CircleAlert
                                size={13}
                                className="node-availability-info"
                                role="img"
                                aria-label={
                                  zh ? "查看不可用原因" : "View reasons"
                                }
                              />
                              <span
                                className="node-availability-info-tooltip"
                                role="tooltip"
                              >
                                {availability.reasons.map((reason, index) => {
                                  const detail = nodeReasonLabel(
                                    reason.condition?.reason,
                                    zh,
                                  );
                                  return (
                                    <span
                                      className="node-availability-reason"
                                      key={index}
                                    >
                                      {nodeStateLabel(reason.kind, zh)}
                                      {detail
                                        ? `${zh ? "：" : ": "}${detail}`
                                        : ""}
                                    </span>
                                  );
                                })}
                              </span>
                            </>
                          )}
                          <span className="placement-node-check">
                            {active && <Check size={14} />}
                          </span>
                        </span>
                      </div>
                      <div className="placement-node-specs">
                        <span>
                          {resource.model === UNLABELED_GPU
                            ? unlabeledGPULabel(zh)
                            : resource.configured
                              ? resource.kind === "device"
                                ? deviceResourceLabel(resource.model, zh)
                                : resource.model
                              : zh
                                ? "未分类 · 未发现设备"
                                : "Unclassified · No device discovered"}
                        </span>
                        <span>
                          <b>{resource.free}</b> / {resource.total}
                          {zh ? " 空闲" : " free"}
                        </span>
                      </div>
                    </button>
                  );
                })}
              </div>
            </div>
          )}
          <div className="placement-selection-summary">
            <div>
              <strong>
                {isUnconfiguredDevice
                  ? mode === "model"
                    ? zh
                      ? `已配置 ${Math.max(1, replicas)} 个 Worker，调度到未发现设备的节点`
                      : `${Math.max(1, replicas)} workers configured for nodes without discovered devices`
                    : zh
                      ? `已选择 ${selected.size} 个未发现设备节点，将创建 ${selected.size} 个 Worker`
                      : `${selected.size} nodes without discovered devices selected, ${selected.size} workers`
                  : kind === "device"
                    ? mode === "model"
                      ? zh
                        ? `已配置 ${Math.max(1, replicas)} 个 Worker，${usingDevices ? "使用设备" : "不使用设备"}`
                        : `${Math.max(1, replicas)} workers configured, ${usingDevices ? "using devices" : "without devices"}`
                      : zh
                        ? `已选择 ${selected.size} 个节点，将创建 ${selected.size} 个 Worker，${usingDevices ? "使用设备" : "不使用设备"}`
                        : `${selected.size} nodes selected, ${selected.size} workers, ${usingDevices ? "using devices" : "without devices"}`
                    : kind === "compute"
                      ? mode === "model"
                        ? zh
                          ? `已配置 ${Math.max(1, replicas)} 个 Worker`
                          : `${Math.max(1, replicas)} workers configured`
                        : zh
                          ? `已选择 ${selected.size} 个节点，将创建 ${selected.size} 个 Worker`
                          : `${selected.size} nodes selected, ${selected.size} workers`
                      : mode === "model"
                        ? zh
                          ? `已配置 ${Math.max(1, replicas)} 个 Worker，共申请 ${requested} 个${kind === "gpu" ? " GPU" : "设备"}`
                          : `${Math.max(1, replicas)} workers configured, ${requested} resources requested`
                        : zh
                          ? `已选择 ${selected.size} 个节点，将创建 ${selected.size} 个 Worker，共申请 ${selected.size * resourceAmount} 个${kind === "gpu" ? " GPU" : "设备"}`
                          : `${selected.size} nodes selected, ${selected.size} workers, ${selected.size * resourceAmount} resources requested`}
              </strong>
              <small>
                {isUnconfiguredDevice
                  ? zh
                    ? "仅按未分类节点调度，设备申请以高级配置为准"
                    : "Schedules unclassified nodes; device requests follow Advanced settings"
                  : kind === "device"
                    ? displayModel
                    : kind === "compute"
                      ? zh
                        ? `通用计算 · ${model}`
                        : `General compute · ${model}`
                      : `${zh ? "单 Worker：" : "Per worker: "}${resourceAmount} × ${displayModel}`}
              </small>
            </div>
            {mode === "model" ? (
              <div
                className={`placement-summary-validation${requested > free || eligibleNames.length === 0 ? " invalid" : ""}`}
              >
                <strong>
                  {requested > free || eligibleNames.length === 0
                    ? zh
                      ? "资源不足"
                      : "Unavailable"
                    : zh
                      ? "资源充足"
                      : "Available"}
                </strong>
                <small>
                  {requested > free
                    ? zh
                      ? `申请量超过可用数量 ${free}`
                      : `Request exceeds ${free} available`
                    : eligibleNames.length === 0
                      ? zh
                        ? "没有单节点可满足该规格"
                        : "No node satisfies this request"
                      : zh
                        ? `${eligibleNames.length} 个节点可承载`
                        : `${eligibleNames.length} eligible nodes`}
                </small>
              </div>
            ) : (
              <button
                type="button"
                onClick={() => {
                  setSelected(new Set());
                  onChange(
                    {
                      nodeSelector: "",
                      replicas: 0,
                      gpu: "0",
                      devices: [],
                    },
                    mode,
                  );
                }}
              >
                {zh ? "清空选择" : "Clear"}
              </button>
            )}
          </div>
        </>
      )}
    </section>
  );
}
