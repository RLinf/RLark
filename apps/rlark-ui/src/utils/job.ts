import type { Job, JobTag, JobType, PlacementMode, PodInfo } from "../data";
import type { RoleResource } from "../types";
import type { CRDJob, CRDJobTask, CRDTask } from "../crdModels";
import { PLACEMENT_DEVICE_ANNOTATION } from "./taskDevices.js";

// A clone is a new grant. Never infer ownership from a mutable display name.
export function jobForClone(source: Job, subjectID?: string): Job {
  return {
    ...source,
    sshPublicKey:
      subjectID && subjectID === source.creatorID ? source.sshPublicKey : "",
  };
}

// 任务名称限制：1-64 个字符，支持中英文、数字、中划线（-）、下划线（_）和英文句号（.）
export const JOB_DISPLAY_NAME_MAX_LENGTH = 64;
export const JOB_DISPLAY_NAME_PATTERN = /^[A-Za-z0-9\u4e00-\u9fa5._-]{1,64}$/;

export function isValidJobDisplayName(name: string): boolean {
  return JOB_DISPLAY_NAME_PATTERN.test(name);
}

// 角色名称与任务名称使用相同的字符与长度限制
export const ROLE_NAME_MAX_LENGTH = JOB_DISPLAY_NAME_MAX_LENGTH;
export const ROLE_NAME_PATTERN = JOB_DISPLAY_NAME_PATTERN;

export function isValidRoleName(name: string): boolean {
  return ROLE_NAME_PATTERN.test(name);
}

const TASK_ROLE_MAP: Record<string, "Actor" | "Rollout" | "Env"> = {
  Actor: "Actor",
  Learner: "Actor",
  Evaluator: "Actor",
  "Scenario Runner": "Actor",
  "Metrics Aggregator": "Actor",
  Collector: "Actor",
  "Calibration Driver": "Actor",
  Rollout: "Rollout",
  "Rollout Worker": "Rollout",
  "Robot Operator": "Rollout",
  "Camera Worker": "Rollout",
  Environment: "Env",
  "Env Worker": "Env",
  Uploader: "Env",
  "Quality Checker": "Env",
  "Robot Worker": "Env",
  "Metrics Worker": "Env",
};

const ROLE_TEMPLATES: Record<JobType, string[]> = {
  RL: ["Actor", "Rollout", "Environment"],
  DataCollection: ["Environment"],
  Evaluation: ["Rollout", "Environment"],
  Custom: [],
};

// 任务类型的持久化载体。写入侧只写这一个规范形式，读取侧在缺失时回落到从
// task.role 反推，以兼容此前创建的存量任务。
export const JOB_TYPE_LABEL = "rlark.io/job-type";
export const POD_INSTANCE_INDEX_LABEL = "rlark.io/instance-index";

export function getNodeRank(
  pod:
    Pick<PodInfo, "taskName" | "taskNamespace" | "instanceIndex"> | undefined,
  tasks: CRDTask[],
): string {
  if (!pod || !pod.taskName || !pod.taskNamespace) return "—";
  const indexValue = pod.instanceIndex;
  if (indexValue === undefined || !/^\d+$/.test(indexValue)) return "—";
  const index = Number(indexValue);
  if (!Number.isInteger(index) || index > 2147483647) return "—";

  const task = tasks.find(
    (task) =>
      task.metadata?.name === pod.taskName &&
      task.metadata?.namespace === pod.taskNamespace,
  );
  const startValue =
    task?.metadata?.annotations?.["rlark.io/ray-node-rank-start"];
  if (startValue === undefined || !/^-?\d+$/.test(startValue)) return "—";
  const rank = Number(startValue) + index;
  return Number.isSafeInteger(rank) ? String(rank) : "—";
}

export { TASK_ROLE_MAP, ROLE_TEMPLATES };

export function mapTaskRole(role: string): "Actor" | "Rollout" | "Env" {
  if (TASK_ROLE_MAP[role]) return TASK_ROLE_MAP[role];
  const lower = role.toLowerCase();
  if (
    lower.includes("env") ||
    lower.includes("uploader") ||
    lower.includes("quality") ||
    lower.includes("metrics worker")
  )
    return "Env";
  if (
    lower.includes("rollout") ||
    lower.includes("camera") ||
    lower.includes("robot operator")
  )
    return "Rollout";
  if (lower.includes("robot")) return "Env";
  if (lower.includes("collect") || lower.includes("eval")) return "Actor";
  return "Actor";
}

export function parseNodeSelector(s: string): Record<string, string> {
  const result: Record<string, string> = {};
  let lastKey = "";
  for (const part of s.split(",")) {
    const eqIdx = part.indexOf("=");
    if (eqIdx >= 0) {
      const k = part.slice(0, eqIdx).trim();
      const v = part.slice(eqIdx + 1).trim();
      if (k) {
        result[k] = v;
        lastKey = k;
      }
    } else if (lastKey) {
      result[lastKey] += "," + part.trim();
    }
  }
  return result;
}

export function parseNodeSelectorStr(s: string): Record<string, string> {
  const result: Record<string, string> = {};
  let lastKey = "";
  for (const part of s.split(",")) {
    const eqIdx = part.indexOf("=");
    if (eqIdx >= 0) {
      const k = part.slice(0, eqIdx).trim();
      const v = part.slice(eqIdx + 1).trim();
      if (k) {
        result[k] = v;
        lastKey = k;
      }
    } else if (lastKey) {
      result[lastKey] += "," + part.trim();
    }
  }
  return result;
}

export function selectorToStr(sel: Record<string, string>): string {
  return Object.entries(sel)
    .map(([k, v]) => `${k}=${v}`)
    .join(",");
}

export type PlacementCluster = {
  id?: string;
  name?: string;
  agentNamespace?: string;
  phase?: string;
  managementMode?: string;
};

// 只有 Online 与服务降级（Downgraded）的集群接受新的调度；停止调度
// （Cordoned）、排空、离线或已下架的集群仍会返回节点，但调度器不会再向
// 其中放置新的 Worker。
export function isClusterSchedulable(cluster: PlacementCluster): boolean {
  if (cluster.managementMode === "NodeOnly") return false;
  return cluster.phase === "Online" || cluster.phase === "Downgraded";
}

// Node CR 位于所属集群的 Agent 命名空间。由 Agent 纳管的集群通常以集群名作为
// 该命名空间，历史或自定义集群可能显式设置 agentNamespace，因此同时接受 id、
// name 与 agentNamespace，避免把可调度节点误判为不可用。
export function schedulableNodeNamespaces(
  clusters: PlacementCluster[],
): Set<string> {
  const namespaces = new Set<string>();
  for (const cluster of clusters) {
    if (!isClusterSchedulable(cluster)) continue;
    for (const value of [cluster.id, cluster.name, cluster.agentNamespace]) {
      if (value) namespaces.add(value);
    }
  }
  return namespaces;
}

// 复制、编辑或编辑后重启的任务可能保留一个已经不存在或已停止调度的集群，
// 此时不能继续沿用该选择。
export function isSchedulableClusterValue(
  value: string,
  clusters: PlacementCluster[],
): boolean {
  return clusters.some(
    (cluster) =>
      isClusterSchedulable(cluster) &&
      (cluster.id === value ||
        cluster.name === value ||
        cluster.agentNamespace === value),
  );
}

// 历史集群的 Cluster 名称与 Agent 命名空间可能不同，一个集群选择值应同时
// 匹配其 id、name 与 agentNamespace，避免把合法节点误判为不属于该集群。
export function clusterNodeNamespaces(
  value: string,
  clusters: PlacementCluster[],
): Set<string> {
  const namespaces = new Set<string>();
  for (const cluster of clusters) {
    if (
      cluster.id !== value &&
      cluster.name !== value &&
      cluster.agentNamespace !== value
    )
      continue;
    for (const candidate of [
      cluster.id,
      cluster.name,
      cluster.agentNamespace,
    ]) {
      if (candidate) namespaces.add(candidate);
    }
  }
  if (namespaces.size === 0 && value) namespaces.add(value);
  return namespaces;
}

// Node 标签读取必须与 Gateway 的 nodemetadata 语义一致。只有管理描述类键允许
// 按 metadata.annotations → metadata.labels → status.observedNodeLabels 依次
// 回退；其余键（例如 kubernetes.io/hostname）只认 status.observedNodeLabels，
// 因为数据面上报的才是这些标签的唯一来源。
const DESCRIPTION_NODE_LABELS = new Set([
  "rlark.io/city",
  "rlark.io/region",
  "rlark.io/gpu-model",
  "rlark.io/device-model",
  "rlark.io/model",
  "rlark.io/node-category",
  "rlark.io/node-category-cloud",
  "rlark.io/node-category-edge",
  "rlark.io/node-category-robot",
]);

export function isDescriptionNodeLabel(key: string): boolean {
  return DESCRIPTION_NODE_LABELS.has(key);
}

export interface NodeLabelSource {
  metadata?: {
    name?: string;
    namespace?: string;
    labels?: Record<string, string>;
    annotations?: Record<string, string>;
  };
  status?: { observedNodeLabels?: Record<string, string> };
}

export type NodeLabelOrigin = "annotations" | "labels" | "observed";

// lookupNodeLabel 复现 Gateway 的取值顺序：存在即命中（包括空字符串），
// 未命中返回 undefined，调用方据此区分「未上报」与「值不匹配」。
export function lookupNodeLabel(
  node: NodeLabelSource,
  key: string,
): { value: string; origin: NodeLabelOrigin } | undefined {
  if (isDescriptionNodeLabel(key)) {
    const sources: Array<
      [NodeLabelOrigin, Record<string, string> | undefined]
    > = [
      ["annotations", node.metadata?.annotations],
      ["labels", node.metadata?.labels],
      ["observed", node.status?.observedNodeLabels],
    ];
    for (const [origin, values] of sources) {
      if (values && values[key] !== undefined) {
        return { value: values[key], origin };
      }
    }
    // gpu-model / device-model 在缺省时回退到通用的 model 描述。
    if (key === "rlark.io/gpu-model" || key === "rlark.io/device-model") {
      return lookupNodeLabel(node, "rlark.io/model");
    }
    return undefined;
  }
  const observed = node.status?.observedNodeLabels;
  return observed && observed[key] !== undefined
    ? { value: observed[key], origin: "observed" }
    : undefined;
}

// nodeReportsObservedLabels 判断数据面是否已上报标签集合。整个字段缺失通常
// 意味着 Node CRD 未升级，API server 把 status.observedNodeLabels 裁剪掉了。
export function nodeReportsObservedLabels(node: NodeLabelSource): boolean {
  return node.status?.observedNodeLabels !== undefined;
}

const NODE_CATEGORY_ORDER = ["cloud", "edge", "robot"] as const;

type NodeCategoryName = (typeof NODE_CATEGORY_ORDER)[number];

function categoryKey(category: NodeCategoryName): string {
  return `rlark.io/node-category-${category}`;
}

function isNodeCategory(value: string): value is NodeCategoryName {
  return (NODE_CATEGORY_ORDER as readonly string[]).includes(value);
}

function parseNodeCategories(
  source: Record<string, string> | undefined,
  legacy: boolean,
): NodeCategoryName[] | undefined {
  const selected = new Set<NodeCategoryName>();
  const raw = source?.["rlark.io/node-category"];
  // 旧格式是逗号分隔的类别名，非法类别无法判定，交给调用方按不匹配处理。
  if (legacy && raw !== undefined && raw !== "") {
    for (const value of raw.split(",")) {
      const category = value.trim();
      if (!isNodeCategory(category)) return undefined;
      selected.add(category);
    }
  }
  for (const category of NODE_CATEGORY_ORDER) {
    const value = source?.[categoryKey(category)];
    if (value === undefined) continue;
    if (value !== "true" && value !== "false") return undefined;
    if (value === "true") selected.add(category);
  }
  return NODE_CATEGORY_ORDER.filter((category) => selected.has(category));
}

// nodeCategories 复现 Gateway 的分类归一：annotations 里任一分类布尔键构成完整
// 来源；否则按 annotations → labels → 上报值取第一个带分类键的 map，绝不跨 map
// 合并。返回 undefined 表示分类元数据畸形，Gateway 会直接报错。
export function nodeCategories(
  node: NodeLabelSource,
): NodeCategoryName[] | undefined {
  const annotations = node.metadata?.annotations;
  if (
    NODE_CATEGORY_ORDER.some(
      (category) => annotations?.[categoryKey(category)] !== undefined,
    )
  ) {
    return parseNodeCategories(annotations, false);
  }
  for (const source of [
    annotations,
    node.metadata?.labels,
    node.status?.observedNodeLabels,
  ]) {
    if (!source) continue;
    if (
      source["rlark.io/node-category"] !== undefined ||
      NODE_CATEGORY_ORDER.some(
        (category) => source[categoryKey(category)] !== undefined,
      )
    ) {
      return parseNodeCategories(source, true);
    }
  }
  return [];
}

// selectorValues 归一选择器取值。单个空值是有意义的匹配值；多值集合里出现空项
// 属于无效选择器，由 Gateway 拒绝，界面按不匹配处理。
export function selectorValues(raw: string): string[] | undefined {
  const values = raw.split(",").map((value) => value.trim());
  if (values.length > 1 && values.some((value) => value === ""))
    return undefined;
  return Array.from(new Set(values)).sort();
}

function isCategorySelector(key: string): boolean {
  return (
    key === "rlark.io/node-category" ||
    (key.startsWith("rlark.io/node-category-") && isDescriptionNodeLabel(key))
  );
}

// selectorNeedsObservedLabels 判断选择器是否包含只能从 status.observedNodeLabels
// 解析的键。描述类键还能从管理员注解读取，节点尚未上报时仍可判定。
export function selectorNeedsObservedLabels(
  selector: Record<string, string>,
): boolean {
  return Object.keys(selector).some((key) => !isDescriptionNodeLabel(key));
}

export type NodeSelectorMatch = "matched" | "unreported" | "mismatched";

// matchNodeSelector 用 Gateway 的语义判断一个 Node 是否满足表单里的
// nodeSelector，并把「节点根本没上报标签」与「标签值不符」区分开，避免把
// CRD 未升级误报成用户选错了节点。
export function matchNodeSelector(
  node: NodeLabelSource,
  selector: Record<string, string>,
): NodeSelectorMatch {
  const matched = Object.entries(selector).every(([key, raw]) => {
    const values = selectorValues(raw);
    if (!values) return false;
    if (isCategorySelector(key)) {
      const categories = nodeCategories(node);
      if (!categories) return false;
      if (key === "rlark.io/node-category")
        return categories.some((category) => values.includes(category));
      const category = key.slice("rlark.io/node-category-".length);
      const value = categories.includes(category as NodeCategoryName)
        ? "true"
        : "false";
      return values.includes(value);
    }
    const found = lookupNodeLabel(node, key);
    return found !== undefined && values.includes(found.value);
  });
  if (matched) return "matched";
  // 只有确实需要原生标签、而节点又从未上报时，才算「无法判定」。
  return selectorNeedsObservedLabels(selector) &&
    !nodeReportsObservedLabels(node)
    ? "unreported"
    : "mismatched";
}

// inferClusterFromSelector 用节点选择器反查源任务所属集群。只在角色还没有
// 集群时调用：返回 null 表示无法唯一确定，调用方应保持原值而不是猜测。
export function inferClusterFromSelector(
  selector: Record<string, string>,
  nodes: NodeLabelSource[],
): string | null {
  if (Object.keys(selector).length === 0) return null;
  // 调用方只传可调度集群的节点，避免复制/编辑的任务被残留节点固定到已停止调度
  // 或已删除的集群。判定复用 Gateway 的取值顺序，未上报标签的节点不参与。
  const namespaces = new Set<string>();
  for (const node of nodes) {
    if (matchNodeSelector(node, selector) !== "matched") continue;
    const namespace = node.metadata?.namespace;
    if (namespace) namespaces.add(namespace);
  }
  // 匹配到多个集群时无法判断用户意图，不能取第一个。
  if (namespaces.size !== 1) return null;
  return namespaces.values().next().value ?? null;
}

// recoverSourceClusters 为复制/编辑任务的源角色恢复所属集群。Job CRD 不保存
// 集群，角色上的 cluster 初始为空，只能按节点选择器反查。它只处理源任务角色，
// 且只在角色自身还没有集群时写入：已恢复或已显式选择的值都不覆盖。反查不到
// 唯一集群时保持空值，交给界面提示用户重新选择。
export function recoverSourceClusters(
  prev: Record<string, RoleResource>,
  sourceRoleIds: Set<string>,
  nodes: NodeLabelSource[],
  clusters: PlacementCluster[],
): Record<string, RoleResource> {
  let changed = false;
  const next: Record<string, RoleResource> = { ...prev };
  for (const [role, resource] of Object.entries(prev)) {
    if (resource.cluster) continue;
    if (!sourceRoleIds.has(role)) continue;
    const namespace = inferClusterFromSelector(
      parseNodeSelectorStr(resource.nodeSelector),
      nodes,
    );
    if (!namespace) continue;
    // 反查结果是节点所在命名空间，需要归一成集群 id，后续逻辑才按同一形式比较。
    const cluster = clusters.find(
      (candidate) =>
        candidate.id === namespace ||
        candidate.name === namespace ||
        candidate.agentNamespace === namespace,
    );
    if (!cluster?.id) continue;
    next[role] = { ...resource, cluster: cluster.id };
    changed = true;
  }
  return changed ? next : prev;
}

// applyDefaultClusters 只给还没有集群的角色补默认值。必须在源任务恢复结束之后
// 调用：先补默认值会让恢复逻辑把默认集群当成用户的显式选择，再也不会回到源任务
// 实际所属的集群。已选集群的角色即便当前不可调度也保持原值，由界面提示重选。
export function applyDefaultClusters(
  prev: Record<string, RoleResource>,
  defaultCluster: string,
): Record<string, RoleResource> {
  if (!defaultCluster) return prev;
  let changed = false;
  const next: Record<string, RoleResource> = { ...prev };
  for (const [role, resource] of Object.entries(prev)) {
    if (resource.cluster) continue;
    next[role] = { ...resource, cluster: defaultCluster };
    changed = true;
  }
  return changed ? next : prev;
}

export function generateJobResourceName(): string {
  const bytes = new Uint8Array(8);
  crypto.getRandomValues(bytes);
  return `jo-${Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("")}`;
}

export function toResourceName(value: string): string {
  return Array.from(value.toLowerCase())
    .map((char) =>
      /^[a-z0-9.-]$/.test(char)
        ? char
        : `-${char.codePointAt(0)?.toString(16)}-`,
    )
    .join("")
    .replace(/-+/g, "-")
    .replace(/^[^a-z0-9]+|[^a-z0-9]+$/g, "");
}

// shortHash 返回输入字符串的短哈希（FNV-1a，6 位十六进制），用于让名字唯一。
function shortHash(s: string): string {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return (h >>> 0).toString(16).padStart(8, "0").slice(0, 6);
}

// toVolumeName 把 mount path 转成合法的 k8s volume 名（DNS-1123 label：
// 小写字母/数字/`-`，最长 63）。非法字符替换为 `-`；如果发生过替换
// （说明不同 path 可能清洗成同一个名字），追加原 path 的短哈希保证唯一。
export function toVolumeName(mountPath: string): string {
  const hadIllegal = /[^a-z0-9/-]/.test(mountPath);
  let name =
    mountPath
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "") || "vol";
  if (hadIllegal) {
    name = `${name}-${shortHash(mountPath)}`;
  }
  if (name.length > 63) {
    const suffix = shortHash(mountPath);
    name = `${name.slice(0, 56).replace(/-+$/g, "")}-${suffix}`;
  }
  return name;
}

// 调度方式只存在于向导表单里：无论选择「自动选择」还是「指定节点」，写出的
// task.placement.nodeSelector 都是同一份 hostname 列表，CR 本身无法区分两者。
// Job 的 task 模板没有自己的 annotations 字段，所以这里把角色到调度方式的映射
// 作为一条 Job 级 annotation 持久化，复制与编辑任务时按角色名取回。
export const PLACEMENT_MODES_ANNOTATION = "rlark.io/placement-modes";

export function serializePlacementModes(
  modes: Record<string, PlacementMode> | undefined,
  roles: string[],
): string | undefined {
  if (!modes) return undefined;
  const entries = roles
    .filter((role) => modes[role] === "model" || modes[role] === "manual")
    .map((role) => [role, modes[role]] as const);
  return entries.length > 0
    ? JSON.stringify(Object.fromEntries(entries))
    : undefined;
}

export function parsePlacementModes(
  raw: string | undefined,
): Record<string, PlacementMode> | undefined {
  if (!raw) return undefined;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    // annotation 是自由文本，解析失败时按「没有记录」处理，交给调用方回退。
    return undefined;
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    return undefined;
  }
  const modes: Record<string, PlacementMode> = {};
  Object.entries(parsed as Record<string, unknown>).forEach(([role, mode]) => {
    if (mode === "model" || mode === "manual") modes[role] = mode;
  });
  return Object.keys(modes).length > 0 ? modes : undefined;
}

export interface RuntimeMode {
  id: string;
  name: string;
  description: string;
  carrierType: string;
  carrierVersion: string;
}

export const RUNTIME_MODES: RuntimeMode[] = [
  {
    id: "persistent",
    name: "常驻任务",
    description:
      "任务启动后一直运行，直到手动停止。适合 Ray cluster、参数服务器、长时间训练。",
    carrierType: "rlinf.io/kubernetes-statefulset",
    carrierVersion: "v1",
  },
  {
    id: "ephemeral",
    name: "一次性任务",
    description:
      "任务运行完脚本后自动退出，完成后按 TTL 回收 Job 和 Pod。适合数据处理、评估脚本、批量推理。",
    carrierType: "rlinf.io/kubernetes-batchjob",
    carrierVersion: "v1",
  },
];

export function getRuntimeMode(id: string): RuntimeMode | undefined {
  return RUNTIME_MODES.find((mode) => mode.id === id);
}

export function generateJobCRD(opts: {
  name: string;
  displayName?: string;
  type: JobType;
  headerRole: string;
  roles: string[];
  roleResources: Record<string, RoleResource>;
  runtimeMode: string;
  runScript: string;
  domain: string;
  tensorBoardDir?: string;
  sshPublicKey?: string;
  tags?: JobTag[];
  placementModes?: Record<string, PlacementMode>;
}): CRDJob {
  const tasks = opts.roles
    .map((role) => {
      const res = opts.roleResources[role];
      if (!res?.image) return null;
      const isHead = role === opts.headerRole;
      const roleEnvs = res?.envs ?? [];
      const roleMounts = res?.mounts ?? [];
      const envVars = [
        ...roleEnvs
          .filter((e) => e.key !== "RLARK_TASK_ROLE")
          .map((e) => ({ name: e.key, value: e.value })),
        { name: "RLARK_TASK_ROLE", value: role },
      ];
      const taskName = toResourceName(role);
      const hostMounts = roleMounts.filter((m) => m.type === "host");
      const storageMounts = roleMounts.filter((m) => m.type === "storage");
      // 表单无法编辑的卷（emptyDir、configMap、secret 等）按原始定义写回，
      // 只把 name 对齐到挂载路径派生的名字，保证 volumes 与 volumeMounts 匹配。
      const opaqueVolumes = roleMounts.flatMap((m) =>
        m.type === "opaque" && m.rawVolume
          ? [{ ...m.rawVolume, name: toVolumeName(m.mountPath) }]
          : [],
      );

      const containerVolumes = hostMounts.map((m) => ({
        name: toVolumeName(m.mountPath),
        hostPath: { path: m.hostPath || m.objectStorage },
      }));

      const storageVolumes = storageMounts.map((m) => {
        const volName = toVolumeName(m.mountPath);
        const pvcSizeGb =
          m.pvcSizeGb === "" ? 10 : Math.min(200, Math.max(1, m.pvcSizeGb));
        return {
          name: volName,
          ephemeral: {
            volumeClaimTemplate: {
              spec: {
                accessModes: ["ReadWriteOnce"],
                ...(m.objectStorage
                  ? { storageClassName: m.objectStorage }
                  : {}),
                resources: {
                  requests: { storage: `${pvcSizeGb}Gi` },
                },
              },
            },
          },
        };
      });

      // 丢失了原始定义的 opaque 挂载无法写出对应的 volume，跳过以免产生悬空引用。
      const allVolumeMounts = roleMounts
        .filter((m) => m.type !== "opaque" || m.rawVolume)
        .map((m) => ({
          name: toVolumeName(m.mountPath),
          mountPath: m.mountPath,
        }));

      return {
        name: taskName,
        head: isHead,
        // 自定义类型没有角色模板，mapTaskRole 的兜底会把任意角色名折叠成 Actor，
        // 丢失用户填写的语义。TaskRole 在 CRD 层不做枚举校验，可以承载自定义
        // 角色名，因此自定义类型直接写回原始角色名。
        role: opts.type === "Custom" ? role : mapTaskRole(role),
        placement: {
          nodeSelector: res ? parseNodeSelector(res.nodeSelector) : {},
        },
        runtime: { kind: "Kubernetes" },
        workload: {
          kind: "rlinf.io/ray",
          version: "v1",
          parameters: {
            role: isHead ? "head" : "worker",
            ...(res?.prepareScript
              ? { prepare: { inline: res.prepareScript } }
              : {}),
            ...(isHead && opts.runScript
              ? { run: { inline: opts.runScript } }
              : {}),
          },
          carrier: {
            type:
              getRuntimeMode(opts.runtimeMode)?.carrierType ??
              "rlinf.io/kubernetes-statefulset",
            version: getRuntimeMode(opts.runtimeMode)?.carrierVersion ?? "v1",
            parameters:
              opts.runtimeMode === "ephemeral"
                ? { completions: res ? Number(res.replicas) : 1 }
                : { replicas: res ? Number(res.replicas) : 1 },
          },
          template: {
            ...(res?.placementDevice !== undefined
              ? {
                  metadata: {
                    annotations: {
                      [PLACEMENT_DEVICE_ANNOTATION]: res.placementDevice,
                    },
                  },
                }
              : {}),
            spec: {
              containers: [
                {
                  name: "main",
                  image: res?.image ?? "",
                  env: envVars.length > 0 ? envVars : undefined,
                  volumeMounts:
                    allVolumeMounts.length > 0 ? allVolumeMounts : undefined,
                  resources: res
                    ? {
                        requests: {
                          ...(res.cpu ? { cpu: res.cpu } : {}),
                          ...(res.memory ? { memory: res.memory } : {}),
                          ...(res.gpu && res.gpu !== "0"
                            ? { "nvidia.com/gpu": res.gpu }
                            : {}),
                          ...Object.fromEntries(
                            (res.devices ?? [])
                              .filter(
                                (d) =>
                                  d.name && d.quantity && d.quantity !== "0",
                              )
                              .map((d) => [d.name, d.quantity]),
                          ),
                        },
                        limits: {
                          ...(res.gpu && res.gpu !== "0"
                            ? { "nvidia.com/gpu": res.gpu }
                            : {}),
                          ...Object.fromEntries(
                            (res.devices ?? [])
                              .filter(
                                (d) =>
                                  d.name && d.quantity && d.quantity !== "0",
                              )
                              .map((d) => [d.name, d.quantity]),
                          ),
                        },
                      }
                    : undefined,
                },
              ],
              volumes: [
                ...(containerVolumes.length > 0 ? containerVolumes : []),
                ...(storageVolumes.length > 0 ? storageVolumes : []),
                ...opaqueVolumes,
              ],
            },
          },
        },
        environments: (() => {
          const envs: Array<{
            type: string;
            version: string;
            parameters: Record<string, unknown>;
          }> = [];
          if (isHead && opts.tensorBoardDir) {
            envs.push({
              type: "rlinf.io/tensorboard",
              version: "v1",
              parameters: { logDir: opts.tensorBoardDir },
            });
          }
          if (res?.advanced?.sharedMemorySize) {
            envs.push({
              type: "rlinf.io/shared-memory",
              version: "v1",
              parameters: { size: res.advanced.sharedMemorySize },
            });
          }
          return envs.length > 0 ? envs : undefined;
        })(),
      };
    })
    .filter((task): task is Exclude<typeof task, null> => task !== null)
    .map((task): CRDJobTask => task);

  const placementModes = serializePlacementModes(
    opts.placementModes,
    opts.roles.filter((role) => opts.roleResources[role]?.image),
  );
  const annotations = {
    ...(opts.displayName ? { "rlark.io/display-name": opts.displayName } : {}),
    ...(placementModes ? { [PLACEMENT_MODES_ANNOTATION]: placementModes } : {}),
  };

  return {
    apiVersion: "rlinf.io/v1alpha1",
    kind: "Job",
    metadata: {
      name: opts.name,
      // 任务类型是用户在向导里显式选择的，必须持久化。读取侧不能只从 task.role
      // 反推：role 是被折叠过的粗粒度分类，自定义类型会被误判成 RL。
      labels: { [JOB_TYPE_LABEL]: opts.type },
      ...(Object.keys(annotations).length > 0 ? { annotations } : {}),
    },
    spec: {
      tasks,
      ...(opts.domain ? { domain: opts.domain } : {}),
      ...(opts.sshPublicKey ? { sshPublicKey: opts.sshPublicKey } : {}),
      ...(opts.tags && opts.tags.length > 0
        ? {
            tags: [
              ...new Map(
                opts.tags
                  .filter((t) => t.key.trim() && t.value.trim())
                  .map((t) => [
                    t.key.trim(),
                    {
                      key: t.key.trim(),
                      values: opts
                        .tags!.filter(
                          (item) => item.key.trim() === t.key.trim(),
                        )
                        .map((item) => item.value.trim())
                        .filter(
                          (value, index, values) =>
                            value && values.indexOf(value) === index,
                        ),
                    },
                  ]),
              ).values(),
            ],
          }
        : {}),
    },
  };
}
