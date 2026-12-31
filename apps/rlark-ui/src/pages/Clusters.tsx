import { hasAuthSession } from "../api";
import { workerSSHCommand, workerSSHAccess } from "../utils/sshKeys";
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
} from "react";
import {
  Activity,
  AlertCircle,
  Check,
  ChevronRight,
  CloudCog,
  Copy as CopyIcon,
  Cpu,
  HardDrive,
  KeyRound,
  MemoryStick,
  Network,
  Package,
  RefreshCw,
  Server,
  Settings,
  TerminalSquare,
  Download,
} from "lucide-react";
import type { Phase } from "../data";
import type { Copy } from "../i18n";
import type { CRDNode } from "../types";
import type { CRDTask } from "../crdModels";
import { useAutoRefresh } from "../hooks";
import { copyText } from "../utils/clipboard";
import {
  categoryLabels,
  DISK_USAGE_WARNING_PERCENT,
  formatResourceQuantity,
  getGPUResourceKey,
  getNodeDeviceModel,
  getNodeDiskUsage,
  getNodeCategories,
  getNodeCategory,
  getNodeGPUModel,
  getNodeLocation,
  getNodeResourceSummary,
  getResourceUsagePercent,
  isBusinessWorkerNode,
  isDiskUsageWarning,
  parseResourceQuantity,
} from "../utils/nodes";
import {
  canOpenWorkerTerminal,
  buildNodeWorkloads,
  isActiveWorkerPhase,
} from "../utils/nodeWorkloads";
import { parentNameFromLabel } from "../utils/crd";
import {
  compareSortValues,
  MetricCard,
  RefreshOverlay,
  SortButton,
  StatusBadge,
  type SortDirection,
} from "../components/shared";
import { NodeResourceBrowser } from "../components/NodeResourceBrowser";
import { formatChinaDateTime } from "../utils/time";
import {
  formatDurationSince,
  nodeAvailabilityNote,
  nodeConditionLabel,
  nodeConditionMessage,
  nodeConditionStatusLabel,
  nodeDegradationState,
  nodeReasonLabel,
  nodeSchedulingBadgeState,
  nodeStateLabel,
} from "../utils/nodeState";
import { pullProgressLabel } from "../utils/pullProgress";

type NodeWorker = {
  creatorID?: string;
  id: string;
  crName: string;
  tenantID: string;
  task?: CRDTask;
  name: string;
  job: string;
  role: string;
  node: string;
  cluster: string;
  domain: string;
  ip: string;
  phase: string;
  requests: Record<string, string | number>;
};

function addRequestedResource(
  totals: Record<string, number>,
  key: string,
  raw?: string | number,
) {
  const value = parseResourceQuantity(key, String(raw ?? ""));
  if (value !== null) totals[key] = (totals[key] ?? 0) + value;
}

function formatRelativeTime(value: string | undefined, zh: boolean): string {
  const elapsed = formatDurationSince(value);
  if (!elapsed) return "—";
  return zh ? `${elapsed}前` : `${elapsed} ago`;
}

export function ClustersPage({
  subjectID,
  copy: c,
  initialView,
  selectedNodeName,
  onNavigate,
  onTaskNavigate,
}: {
  copy: Copy;
  subjectID?: string;
  initialView?: "clusters" | "nodes";
  selectedNodeName?: string;
  onNavigate?: (name?: string) => void;
  onTaskNavigate?: (name: string) => void;
}) {
  const zh = c.nav.overview === "总览";
  const searchParams = new URLSearchParams(window.location.search);
  const requestedCategory = searchParams.get("category");
  const initialCategory =
    requestedCategory === "cloud" ||
    requestedCategory === "edge" ||
    requestedCategory === "robot" ||
    requestedCategory === "unknown"
      ? requestedCategory
      : "all";
  const initialQuery = searchParams.get("city") ?? searchParams.get("q") ?? "";
  const [realNodes, setRealNodes] = useState<CRDNode[]>([]);
  const [nodeWorkloads, setNodeWorkloads] = useState<
    Record<string, { jobs: string[]; workers: number }>
  >({});
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const resourceView = initialView ?? "clusters";
  const [selectedClusterNs, setSelectedClusterNs] = useState<string | null>(
    null,
  );

  const fetchNodes = async (isInitial = true) => {
    if (isInitial) setLoading(true);
    setError("");
    try {
      const [nodes, tasks, pods] = await Promise.all([
        nodesApi.list(),
        tasksApi.list(),
        podsApi.list(),
      ]);
      setRealNodes(nodes);
      setNodeWorkloads(buildNodeWorkloads(tasks, pods));
    } catch (e) {
      setRealNodes([]);
      setNodeWorkloads({});
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };

  useAutoRefresh(fetchNodes, 10000);

  // Reset the detail-page container's scrollTop whenever the selected node
  // changes. The node detail view is rendered inside an
  // `overflow: hidden auto` container; browser scroll-restore (and any prior
  // interaction that left the container scrolled) would otherwise hide the
  // top heading and action bar below the viewport.
  useEffect(() => {
    if (!selectedNodeName) return;
    const container = document.querySelector(".node-detail-page");
    if (container) container.scrollTop = 0;
  }, [selectedNodeName]);

  const handleRefresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await fetchNodes(false);
    } finally {
      setRefreshing(false);
    }
  };

  const workerNodes = useMemo(
    () => realNodes.filter(isBusinessWorkerNode),
    [realNodes],
  );

  const clustersList = useMemo(() => {
    const map = new Map<string, CRDNode[]>();
    for (const n of workerNodes) {
      const ns = n.metadata.namespace ?? "default";
      if (!map.has(ns)) map.set(ns, []);
      map.get(ns)!.push(n);
    }
    return Array.from(map.entries()).sort((a, b) => a[0].localeCompare(b[0]));
  }, [workerNodes]);

  const selectedCluster =
    clustersList.find(([ns]) => ns === selectedClusterNs) ?? clustersList[0];
  const selectedClusterNodes = selectedCluster?.[1] ?? [];

  const onlineClusters = clustersList.filter(([, nsNodes]) =>
    nsNodes.some((n) => n.status?.phase === "Online"),
  ).length;
  const totalNodes = workerNodes.length;

  if (loading) {
    return (
      <div className="page-content resource-page cluster-page">
        <div className="section-heading">
          <div>
            <span className="eyebrow">{c.clusters.eyebrow}</span>
            <h2>{c.clusters.title}</h2>
            <p>{c.clusters.desc}</p>
          </div>
        </div>
        <p className="muted">{zh ? "加载中..." : "Loading..."}</p>
      </div>
    );
  }

  if (error) {
    return (
      <div className="page-content resource-page cluster-page">
        <div className="section-heading">
          <div>
            <span className="eyebrow">{c.clusters.eyebrow}</span>
            <h2>{c.clusters.title}</h2>
            <p>{c.clusters.desc}</p>
          </div>
          <button
            className="secondary-button"
            onClick={handleRefresh}
            disabled={refreshing}
            aria-busy={refreshing}
          >
            <RefreshCw
              size={16}
              className={refreshing ? "job-action-loading" : ""}
            />
            {refreshing
              ? zh
                ? "刷新中..."
                : "Refreshing..."
              : c.common.refresh}
          </button>
        </div>
        <div className="cert-error" style={{ marginBottom: 12 }}>
          {error}
        </div>
      </div>
    );
  }

  const selectedMatches = selectedNodeName
    ? realNodes.filter((n) =>
        selectedNodeName.includes("/")
          ? `${n.metadata.namespace ?? ""}/${n.metadata.name}` ===
            selectedNodeName
          : n.metadata.name === selectedNodeName,
      )
    : [];
  const selectedNodeObj =
    selectedMatches.length === 1 ? selectedMatches[0] : null;

  if (selectedNodeName && !selectedNodeObj) {
    return (
      <div className="page-content resource-page node-detail-page">
        <div className="section-heading">
          <div>
            <button
              className="plain-button back-button"
              onClick={() => onNavigate?.()}
            >
              ← {zh ? "返回节点列表" : "Back"}
            </button>
            <span className="eyebrow">
              <Settings size={13} />
              {zh ? "节点详情" : "Node Detail"}
            </span>
          </div>
        </div>
        <section className="panel node-properties-panel">
          <h2>
            {selectedMatches.length > 1
              ? zh
                ? "节点名称不唯一"
                : "Ambiguous node name"
              : zh
                ? "节点不可用"
                : "Node unavailable"}
          </h2>
          <p>
            {zh
              ? "请从节点列表选择带有明确集群范围的节点。"
              : "Select a node with an explicit cluster scope from the list."}
          </p>
          <button
            className="secondary-button"
            disabled={refreshing}
            onClick={() => void handleRefresh()}
          >
            {zh ? "刷新" : "Refresh"}
          </button>
        </section>
      </div>
    );
  }

  if (selectedNodeName && selectedNodeObj) {
    return (
      <div className="page-content resource-page node-detail-page">
        <div className="section-heading">
          <div>
            <button
              className="plain-button back-button"
              onClick={() => onNavigate?.()}
            >
              ← {zh ? "返回节点列表" : "Back"}
            </button>
            <span className="eyebrow">
              <Settings size={13} />
              {zh ? "节点详情" : "Node Detail"}
            </span>
          </div>
        </div>
        <NodeDetailReal
          subjectID={subjectID}
          node={selectedNodeObj}
          copy={c}
          onTaskNavigate={onTaskNavigate}
        />
      </div>
    );
  }

  return (
    <div
      className={`page-content resource-page cluster-page${
        resourceView === "clusters"
          ? " cluster-overview-page refreshable-region page-refresh-region"
          : ""
      }${resourceView === "clusters" && refreshing ? " is-refreshing" : ""}`}
      aria-busy={resourceView === "clusters" ? refreshing : undefined}
    >
      <div className="section-heading">
        <div>
          <span className="eyebrow">{c.clusters.eyebrow}</span>
          <h2>
            {resourceView === "nodes"
              ? zh
                ? "节点管理"
                : "Node Management"
              : c.clusters.title}
          </h2>
          <p>
            {resourceView === "nodes"
              ? zh
                ? "统一查看和管理各集群中的算力节点与具身设备。"
                : "View and manage compute nodes and embodied devices across clusters."
              : c.clusters.desc}
          </p>
        </div>
        {resourceView === "clusters" && (
          <button
            className="secondary-button"
            onClick={handleRefresh}
            disabled={refreshing}
            aria-busy={refreshing}
          >
            <RefreshCw
              size={16}
              className={refreshing ? "job-action-loading" : ""}
            />
            {refreshing
              ? zh
                ? "刷新中..."
                : "Refreshing..."
              : c.common.refresh}
          </button>
        )}
      </div>
      {resourceView === "clusters" && (
        <section className="cluster-overview-grid">
          <MetricCard
            icon={Network}
            tone="blue"
            label={zh ? "集群总数" : "Clusters"}
            value={`${clustersList.length}`}
            note={`${onlineClusters} ${c.status.Online}`}
          />
          <MetricCard
            icon={Server}
            tone="mint"
            label={zh ? "节点总数" : "Nodes"}
            value={`${totalNodes}`}
            note={`${workerNodes.filter((n) => n.status?.phase === "Online").length} ${c.status.Online}`}
          />
          <MetricCard
            icon={Activity}
            tone="orange"
            label={zh ? "在线率" : "Online Rate"}
            value={`${totalNodes > 0 ? Math.round((workerNodes.filter((n) => n.status?.phase === "Online").length / totalNodes) * 100) : 0}%`}
            note={`${workerNodes.filter((n) => n.status?.phase === "Online").length}/${totalNodes} ${zh ? "在线" : "online"}`}
          />
        </section>
      )}
      {resourceView === "clusters" && (
        <>
          <section className="cluster-topology-grid">
            <div className="panel cluster-map-card">
              <div className="panel-title">
                <div>
                  <span>{zh ? "分布" : "Distribution"}</span>
                  <h3>{zh ? "集群分布" : "Cluster Distribution"}</h3>
                </div>
              </div>
              <div className="cluster-map">
                <div className="map-grid" />
                {clustersList.map(([ns, nsNodes], index) => (
                  <button
                    key={ns}
                    className={`map-pin pin-${index} ${selectedCluster?.[0] === ns ? "active" : ""}`}
                    onClick={() => setSelectedClusterNs(ns)}
                  >
                    <span>
                      <CloudCog size={15} />
                    </span>
                    <strong>{ns}</strong>
                    <small>
                      {nsNodes.length} {zh ? "节点" : "nodes"}
                    </small>
                  </button>
                ))}
              </div>
            </div>
            <ClusterDetailReal
              namespace={selectedCluster?.[0] ?? ""}
              nodes={selectedClusterNodes}
              copy={c}
            />
          </section>
        </>
      )}
      {resourceView === "nodes" && (
        <section className="nodes-resource-section">
          <NodeResourceBrowser
            nodes={workerNodes}
            nodeWorkloads={nodeWorkloads}
            copy={c}
            initialCategory={initialCategory}
            initialQuery={initialQuery}
            onRefresh={handleRefresh}
            refreshing={refreshing}
            onSelectNode={(name, namespace) =>
              onNavigate?.(`${namespace ?? ""}/${name}`)
            }
          />
        </section>
      )}
      <RefreshOverlay
        visible={resourceView === "clusters" && refreshing}
        label={zh ? "正在刷新集群概览" : "Refreshing cluster overview"}
      />
    </div>
  );
}

// formatBytes converts a byte count into a human-readable string (B/KB/MB/GB).
function formatBytes(bytes: number): string {
  if (!bytes || bytes < 0) return "0B";
  const GB = 1024 * 1024 * 1024;
  const MB = 1024 * 1024;
  const KB = 1024;
  if (bytes >= GB) return (bytes / GB).toFixed(1) + "GB";
  if (bytes >= MB) return (bytes / MB).toFixed(1) + "MB";
  if (bytes >= KB) return (bytes / KB).toFixed(1) + "KB";
  return bytes + "B";
}

// nodePhaseTitle explains a degraded phase from the controller-written Degraded
// condition so the UI never implies a cause the controller did not report.
function nodePhaseTitle(node: CRDNode, zh: boolean): string | undefined {
  if (node.status?.phase !== "Degraded") return undefined;
  const degradation = nodeDegradationState(node);
  const detail = nodeReasonLabel(degradation.condition?.reason, zh);
  return detail
    ? `${nodeStateLabel("degraded", zh)}${zh ? "：" : ": "}${detail}`
    : undefined;
}

export function ClusterDetailReal({
  namespace,
  nodes: clusterNodes,
  copy: c,
}: {
  namespace: string;
  nodes: CRDNode[];
  copy: Copy;
}) {
  const zh = c.nav.overview === "总览";
  const onlineCount = clusterNodes.filter(
    (n) => n.status?.phase === "Online",
  ).length;
  const phase: Phase = onlineCount > 0 ? "Online" : "Offline";
  const sortedNodes = [...clusterNodes].sort((a, b) =>
    a.metadata.name.localeCompare(b.metadata.name, zh ? "zh-CN" : "en", {
      numeric: true,
    }),
  );
  return (
    <div className="panel selected-cluster-panel">
      <div className="cluster-detail-header">
        <div className="cluster-detail-title">
          <CloudCog size={18} />
          <strong>{namespace}</strong>
          <StatusBadge phase={phase} copy={c} />
        </div>
        <div className="cluster-detail-meta">
          <span>
            {clusterNodes.length} {zh ? "节点" : "nodes"}
          </span>
          <i className="dot" />
          <span>
            {onlineCount} {zh ? "在线" : "online"}
          </span>
          <i className="dot" />
          <span>
            {Array.from(
              new Set(clusterNodes.map((n) => n.spec.agentType ?? "—")),
            ).join(", ") || "—"}
          </span>
        </div>
      </div>
      <div className="cluster-node-table-wrap">
        <table className="cluster-node-table">
          <thead>
            <tr>
              <th>{zh ? "节点名称" : "Name"}</th>
              <th>{zh ? "类型" : "Type"}</th>
              <th>{zh ? "接入状态" : "Connection"}</th>
              <th>{zh ? "上次心跳" : "Last heartbeat"}</th>
              <th>{zh ? "状态变化时间" : "Status changed"}</th>
              <th>{zh ? "物理位置" : "Location"}</th>
              <th>{zh ? "节点 IP" : "Node IP"}</th>
              <th>{zh ? "资源与空闲" : "Resources"}</th>
              <th>{zh ? "型号" : "Model"}</th>
            </tr>
          </thead>
          <tbody>
            {sortedNodes.map((node) => {
              const category = getNodeCategory(node);
              const categoryInfo = categoryLabels[category];
              const resource = getNodeResourceSummary(node, zh);
              const address =
                node.status?.addresses?.find(
                  (item) => item.type === "InternalIP",
                )?.address ??
                node.status?.addresses?.[0]?.address ??
                "—";
              return (
                <tr key={node.metadata.name}>
                  <td>
                    <strong>{node.metadata.name}</strong>
                  </td>
                  <td>
                    <small>{zh ? categoryInfo.zh : categoryInfo.en}</small>
                  </td>
                  <td title={nodePhaseTitle(node, zh)}>
                    <StatusBadge
                      phase={(node.status?.phase ?? "Offline") as Phase}
                      copy={c}
                    />
                  </td>
                  <td>
                    <small>
                      {node.status?.lastHeartbeatTime
                        ? formatChinaDateTime(node.status.lastHeartbeatTime)
                        : "—"}
                    </small>
                  </td>
                  <td>
                    <small>
                      {node.status?.lastStatusChangeTime
                        ? formatChinaDateTime(node.status.lastStatusChangeTime)
                        : "—"}
                    </small>
                  </td>
                  <td>
                    <small>{getNodeLocation(node) || "—"}</small>
                  </td>
                  <td>
                    <code>{address}</code>
                  </td>
                  <td>
                    {resource.lines.length ? (
                      resource.lines.map((line) => (
                        <small key={line.key} className="cluster-resource-line">
                          {line.primary}
                        </small>
                      ))
                    ) : (
                      <small>{resource.primary}</small>
                    )}
                  </td>
                  <td>
                    {resource.lines.length ? (
                      resource.lines.map((line) => (
                        <small key={line.key} className="cluster-resource-line">
                          {line.secondary}
                        </small>
                      ))
                    ) : (
                      <small>—</small>
                    )}
                  </td>
                </tr>
              );
            })}
            {clusterNodes.length === 0 && (
              <tr>
                <td
                  colSpan={7}
                  style={{ textAlign: "center", padding: "16px" }}
                >
                  <small className="muted">
                    {zh ? "暂无节点" : "No nodes"}
                  </small>
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function NodeDetailReal({
  subjectID,
  adminMode = false,
  node,
  copy: c,
  onTaskNavigate,
  showConditions = false,
}: {
  node: CRDNode;
  copy: Copy;
  onTaskNavigate?: (name: string) => void;
  subjectID?: string;
  adminMode?: boolean;
  showConditions?: boolean;
}) {
  const zh = c.nav.overview === "总览";
  const serviceOnly =
    node.spec.runtime?.type === "Docker" || node.spec.runtime?.type === "Raw";
  const [nodeWorkers, setNodeWorkers] = useState<NodeWorker[]>([]);
  useAutoRefresh(
    async () => {
      if (serviceOnly) {
        setNodeWorkers([]);
        return;
      }
      const [taskItems, podItems] = await Promise.all([
        tasksApi.list(),
        podsApi.list(),
      ]);
      const tasks = new Map<string, CRDTask>(
        taskItems.map((task) => [
          `${task.metadata?.namespace}/${task.metadata?.name}`,
          task,
        ]),
      );
      const workers: NodeWorker[] = (podItems as Record<string, unknown>[])
        .filter(
          (pod: {
            metadata?: { namespace?: string };
            status?: { node?: string; phase?: string };
          }) =>
            pod.status?.node === node.metadata.name &&
            pod.metadata?.namespace === node.metadata.namespace &&
            isActiveWorkerPhase(pod.status?.phase),
        )
        .map(
          (pod: {
            metadata?: {
              name?: string;
              namespace?: string;
              labels?: Record<string, string>;
              annotations?: Record<string, string>;
            };
            spec?: { taskName?: string; podName?: string; domain?: string };
            status?: { phase?: string; ip?: string };
          }) => {
            const task = tasks.get(
              `${pod.metadata?.namespace}/${pod.spec?.taskName}`,
            );
            // The Job name lives in an annotation because the label holds a
            // digest. A Pod whose Job name cannot be read is still a real
            // Worker on the Node, so keep the row and leave the column blank.
            const job = parentNameFromLabel(task?.metadata, "rlinf.io/job");
            return {
              id: `${pod.metadata?.namespace ?? ""}/${pod.metadata?.name ?? ""}`,
              creatorID: pod.metadata?.annotations?.["rlark.io/created-by"],
              crName: pod.metadata?.name ?? "",
              task,
              tenantID:
                pod.metadata?.labels?.["rlark.io/tenant-id"] || "default",
              name: pod.spec?.podName || pod.metadata?.name || "—",
              job: job || "—",
              role:
                task?.metadata?.annotations?.["rlark.io/ray-role"] ??
                task?.spec?.role ??
                "—",
              node: node.metadata.name,
              cluster: pod.metadata?.namespace ?? "default",
              domain: pod.spec?.domain ?? "",
              ip: pod.status?.ip ?? "—",
              phase: pod.status?.phase ?? "Pending",
              requests:
                task?.spec?.workload.template?.spec?.containers?.find(
                  (container) => container.name === "main",
                )?.resources?.requests ?? {},
            };
          },
        );
      setNodeWorkers(workers.sort((a, b) => a.name.localeCompare(b.name)));
    },
    10000,
    [node.metadata.namespace, node.metadata.name, serviceOnly],
  );
  const phase = (node.status?.phase ?? "Offline") as Phase;
  const schedulingBadge = nodeSchedulingBadgeState(node);
  const schedulingNote = nodeAvailabilityNote(node, zh);
  const labels = node.status?.observedNodeLabels ?? {};
  const addresses = node.status?.addresses ?? [];
  const internalAddress =
    addresses.find((address) => address.type === "InternalIP")?.address ??
    addresses[0]?.address ??
    "—";
  const categories = getNodeCategories(node);
  const capacity = node.status?.capacity ?? {};
  const allocatable = node.status?.allocatable ?? {};
  const requestedFallback = useMemo(() => {
    const totals: Record<string, number> = {};
    nodeWorkers.forEach((worker) =>
      Object.entries(worker.requests).forEach(([key, value]) =>
        addRequestedResource(totals, key, value),
      ),
    );
    return Object.fromEntries(
      Object.entries(totals).map(([key, value]) => [key, String(value)]),
    );
  }, [nodeWorkers]);
  // status.used is allocated Pod requests, not real-time utilization. The local
  // fallback is also requests aggregated from the displayed Workers.
  const reportedUsed = node.status?.used ?? {};
  const used =
    Object.keys(reportedUsed).length > 0 ? reportedUsed : requestedFallback;
  const pullProgress = node.status?.pullProgress ?? [];
  const getPercent = (key: string) => {
    const rawUsed = used[key];
    if (!rawUsed && (allocatable[key] ?? capacity[key])) return 0;
    if (rawUsed?.endsWith("%"))
      return Math.min(100, Math.max(0, Number.parseFloat(rawUsed)));
    const usedNumber = parseResourceQuantity(key, rawUsed);
    const capacityNumber = parseResourceQuantity(
      key,
      allocatable[key] ?? capacity[key],
    );
    return usedNumber !== null && capacityNumber !== null && capacityNumber > 0
      ? Math.min(
          100,
          Math.max(0, Math.round((usedNumber / capacityNumber) * 100)),
        )
      : null;
  };
  const formatUsedResource = (key: string) => {
    const raw = used[key];
    if (!raw && (allocatable[key] ?? capacity[key])) {
      return formatResourceQuantity(key, "0", zh);
    }
    if (raw?.endsWith("%")) {
      const capacityValue = parseResourceQuantity(
        key,
        allocatable[key] ?? capacity[key],
      );
      const percent = Number.parseFloat(raw);
      if (capacityValue !== null && Number.isFinite(percent)) {
        return formatResourceQuantity(
          key,
          String((capacityValue * percent) / 100),
          zh,
        );
      }
    }
    return formatResourceQuantity(key, raw, zh);
  };
  const formatAvailableResource = (key: string) => {
    const total = parseResourceQuantity(key, allocatable[key] ?? capacity[key]);
    const requested = used[key]?.endsWith("%")
      ? total !== null
        ? (total * Number.parseFloat(used[key])) / 100
        : null
      : parseResourceQuantity(key, used[key]);
    if (total === null) return "—";
    return formatResourceQuantity(
      key,
      String(Math.max(0, total - (requested ?? 0))),
      zh,
    );
  };
  const gpuResourceKey = getGPUResourceKey(node);
  const resourceKeys = Array.from(
    new Set([
      ...Object.keys(capacity),
      ...Object.keys(allocatable),
      ...Object.keys(used),
    ]),
  );
  const hasGPUResource = resourceKeys.includes(gpuResourceKey);
  const deviceResourceKeys = resourceKeys.filter(
    (key) => key === "rlinf.io/device" || key.startsWith("rlinf.io/device-"),
  );
  const deviceLabel = (key: string) => {
    const model = key.replace(/^rlinf\.io\/device-?/, "");
    if (!model) return zh ? "端侧设备" : "Edge device";
    const reportedModel = labels["rlark.io/model"];
    if (deviceResourceKeys.length === 1 && reportedModel) return reportedModel;
    return model
      .split("-")
      .filter(Boolean)
      .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
      .join(" ");
  };
  const diskKey = "ephemeral-storage";
  const diskUsage = getNodeDiskUsage(node);
  const diskPercent =
    diskUsage?.percent ??
    getResourceUsagePercent(
      diskKey,
      used[diskKey],
      allocatable[diskKey] ?? capacity[diskKey],
    );
  const diskWarning =
    isDiskUsageWarning(node) ||
    (diskPercent !== null && diskPercent >= DISK_USAGE_WARNING_PERCENT);
  const resourceItems = [
    { key: "cpu", label: "CPU", icon: Cpu, available: true },
    {
      key: "memory",
      label: zh ? "内存" : "Memory",
      icon: MemoryStick,
      available: true,
    },
    {
      key: "ephemeral-storage",
      label: zh ? "磁盘" : "Storage",
      icon: HardDrive,
      available: Boolean(
        diskUsage ??
        allocatable["ephemeral-storage"] ??
        capacity["ephemeral-storage"],
      ),
    },
    {
      key: gpuResourceKey,
      label: "GPU",
      icon: Activity,
      available: hasGPUResource,
    },
    ...deviceResourceKeys.map((key) => ({
      key,
      label: deviceLabel(key),
      icon: Package,
      available: true,
    })),
    ...(deviceResourceKeys.length === 0
      ? [
          {
            key: "rlinf.io/device",
            label: zh ? "端侧设备" : "Edge device",
            icon: Package,
            available: false,
          },
        ]
      : []),
  ];
  const created = formatChinaDateTime(node.metadata.creationTimestamp);
  const conditionOrder = [
    "AgentConnected",
    "Ready",
    "RuntimeReady",
    "NetworkReady",
    "StorageReady",
    "DeviceReady",
    "ResourcePressure",
    "Draining",
    "Degraded",
  ];
  const conditions = [...(node.status?.conditions ?? [])].sort(
    (left, right) => {
      const leftOrder = conditionOrder.indexOf(left.type);
      const rightOrder = conditionOrder.indexOf(right.type);
      return (
        (leftOrder === -1 ? conditionOrder.length : leftOrder) -
          (rightOrder === -1 ? conditionOrder.length : rightOrder) ||
        left.type.localeCompare(right.type)
      );
    },
  );
  return (
    <>
      <div className="node-resource-detail node-insight-detail">
        <header className="node-insight-hero">
          <div className="node-insight-identity">
            <span className={`node-insight-icon ${phase.toLowerCase()}`}>
              <Server size={22} />
            </span>
            <div>
              <span className="eyebrow">
                {zh ? "节点运行概况" : "Node overview"}
              </span>
              <h3>{node.metadata.name}</h3>
              <p>
                <Network size={13} /> {node.metadata.namespace ?? "default"}
                <span />
                {internalAddress}
              </p>
            </div>
          </div>
          <div className="node-insight-state">
            <StatusBadge phase={phase} copy={c} />
            <span
              className={
                schedulingBadge === "schedulable"
                  ? "schedule-chip"
                  : "schedule-chip blocked"
              }
              title={schedulingNote === "—" ? undefined : schedulingNote}
              aria-label={schedulingNote === "—" ? undefined : schedulingNote}
            >
              {nodeStateLabel(schedulingBadge, zh)}
            </span>
          </div>
        </header>

        <div className="node-insight-facts">
          <div>
            <small>{zh ? "节点类型" : "Node type"}</small>
            <strong>
              {categories
                .map((value) =>
                  zh ? categoryLabels[value].zh : categoryLabels[value].en,
                )
                .join(" / ")}
            </strong>
          </div>
          <div>
            <small>{zh ? "接入形态" : "Agent type"}</small>
            <strong>
              {node.spec.runtime?.type ?? node.spec.agentType ?? "—"}
            </strong>
          </div>
          <div>
            <small>{zh ? "系统 / 架构" : "System / Arch"}</small>
            <strong>
              {node.status?.agentService?.os ??
                node.status?.nodeInfo?.operatingSystem ??
                "—"}{" "}
              ·{" "}
              {node.status?.agentService?.architecture ??
                node.status?.nodeInfo?.architecture ??
                "—"}
            </strong>
          </div>
          <div>
            <small>{zh ? "Agent 版本" : "Agent version"}</small>
            <strong>
              {node.status?.agentService?.version ??
                node.status?.nodeInfo?.agentVersion ??
                "—"}
            </strong>
          </div>
        </div>

        <div className="node-insight-layout">
          <div className="node-insight-main">
            <section className="node-insight-section">
              <div className="node-insight-section-head">
                <div>
                  <span>{zh ? "健康与容量" : "Health & capacity"}</span>
                  <small>
                    {zh
                      ? "资源占用按运行 Worker 申请统计，压力来自节点状态"
                      : "Usage uses Worker requests; pressure uses node status"}
                  </small>
                </div>
              </div>
              {serviceOnly ? (
                <p>
                  {zh
                    ? "未采集资源库存与工作负载；不能据此推断可用容量或负载为零"
                    : "Inventory and workloads are not observed; available capacity and zero usage cannot be inferred"}
                </p>
              ) : (
                <div className="node-capacity-grid">
                  {resourceItems.map(
                    ({ key, label, icon: Icon, available }) => {
                      const percent =
                        key === "ephemeral-storage"
                          ? diskPercent
                          : available
                            ? getPercent(key)
                            : null;
                      const usedLabel =
                        key === "ephemeral-storage" && diskUsage
                          ? zh
                            ? "已使用"
                            : "Used"
                          : zh
                            ? "已请求"
                            : "Requested";
                      const usedValue =
                        key === "ephemeral-storage" && diskUsage
                          ? formatResourceQuantity(
                              key,
                              String(diskUsage.usedBytes),
                              zh,
                            )
                          : formatUsedResource(key);
                      const totalValue =
                        key === "ephemeral-storage" && diskUsage
                          ? formatResourceQuantity(
                              key,
                              String(diskUsage.capacityBytes),
                              zh,
                            )
                          : formatResourceQuantity(
                              key,
                              allocatable[key] ?? capacity[key],
                              zh,
                            );
                      const availableValue =
                        key === "ephemeral-storage" && diskUsage
                          ? formatResourceQuantity(
                              key,
                              String(diskUsage.availableBytes),
                              zh,
                            )
                          : formatAvailableResource(key);
                      return (
                        <div
                          className={`node-capacity-card${
                            key === "ephemeral-storage" && diskWarning
                              ? " is-warning"
                              : ""
                          }`}
                          key={key}
                        >
                          <div className="node-capacity-title">
                            <span>
                              <Icon size={16} />
                            </span>
                            <strong>{label}</strong>
                            {key === "ephemeral-storage" && diskWarning && (
                              <span
                                className="node-capacity-alert"
                                tabIndex={0}
                                aria-label={
                                  zh
                                    ? "查看磁盘异常详情"
                                    : "View disk alert details"
                                }
                              >
                                <AlertCircle size={16} />
                                <span
                                  className="node-capacity-alert-tooltip"
                                  role="status"
                                >
                                  <strong>
                                    {zh
                                      ? "健康与容量告警"
                                      : "Health & capacity alert"}
                                  </strong>
                                  <small>
                                    {node.status?.diskPressure
                                      ? zh
                                        ? "节点存在磁盘压力，请及时清理空间"
                                        : "Node disk pressure detected; free up space"
                                      : zh
                                        ? `磁盘使用率已达到 ${diskPercent ?? 90}%，请及时清理空间`
                                        : `Disk usage reached ${diskPercent ?? 90}%; free up space`}
                                  </small>
                                </span>
                              </span>
                            )}
                          </div>
                          <div className="node-capacity-progress">
                            <div className="node-capacity-track">
                              <i style={{ width: `${percent ?? 0}%` }} />
                            </div>
                            <b>
                              {available
                                ? percent === null
                                  ? "—"
                                  : `${percent}%`
                                : zh
                                  ? "无"
                                  : "None"}
                            </b>
                          </div>
                          <div className="node-capacity-amounts">
                            <span>
                              <em>{usedLabel}</em>
                              <strong>
                                {available ? usedValue : zh ? "无" : "None"}
                              </strong>
                            </span>
                            <span>
                              <em>{zh ? "总量" : "Total"}</em>
                              <strong>
                                {available ? totalValue : zh ? "无" : "None"}
                              </strong>
                            </span>
                            <span>
                              <em>{zh ? "剩余量" : "Available"}</em>
                              <strong>
                                {available
                                  ? availableValue
                                  : zh
                                    ? "无"
                                    : "None"}
                              </strong>
                            </span>
                          </div>
                        </div>
                      );
                    },
                  )}
                </div>
              )}
            </section>

            {pullProgress.length > 0 && (
              <section className="node-insight-section">
                <div className="node-insight-section-head">
                  <div>
                    <span>
                      <Download size={13} style={{ verticalAlign: -2 }} />{" "}
                      {zh ? "镜像拉取进度" : "Image Pull Progress"}
                    </span>
                    <small>
                      {zh
                        ? "节点正在拉取的镜像及其进度"
                        : "Images currently being pulled on this node"}
                    </small>
                  </div>
                </div>
                <div className="node-pull-progress-list">
                  {pullProgress.map((p, i) => {
                    const pct =
                      p.total > 0
                        ? Math.min(
                            100,
                            Math.round((p.downloaded / p.total) * 100),
                          )
                        : 0;
                    const isPulling = p.status === "pulling";
                    return (
                      <div className="node-pull-progress-entry" key={i}>
                        <div className="node-pull-progress-header">
                          <code className="node-pull-image" title={p.image}>
                            {p.image}
                          </code>
                          <span className={`node-pull-status chip-${p.status}`}>
                            {pullProgressLabel(p.message, p.status, zh)}
                          </span>
                        </div>
                        {isPulling && p.total > 0 && (
                          <div className="node-pull-progress-bar">
                            <i style={{ width: `${pct}%` }} />
                            <b>{pct}%</b>
                          </div>
                        )}
                        {(p.total > 0 || p.speed > 0) && (
                          <div className="node-pull-progress-meta">
                            {p.total > 0 && (
                              <span>
                                {formatBytes(p.downloaded)} /{" "}
                                {formatBytes(p.total)}
                              </span>
                            )}
                            {p.speed > 0 && (
                              <span>{formatBytes(p.speed)}/s</span>
                            )}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </section>
            )}
          </div>

          <aside className="node-insight-side">
            <section className="node-insight-section">
              <div className="node-insight-section-head">
                <div>
                  <span>{zh ? "基础信息" : "Details"}</span>
                </div>
              </div>
              <dl className="node-info-list">
                <div>
                  <dt>{zh ? "所属集群" : "Cluster"}</dt>
                  <dd>{node.metadata.namespace ?? "default"}</dd>
                </div>
                <div>
                  <dt>{zh ? "内部地址" : "Internal IP"}</dt>
                  <dd>
                    <code>{internalAddress}</code>
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "物理位置" : "Location"}</dt>
                  <dd>
                    {getNodeLocation(node) || (zh ? "未标注" : "Unlabeled")}
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "节点分类" : "Category"}</dt>
                  <dd>
                    {categories
                      .map((value) =>
                        zh
                          ? categoryLabels[value].zh
                          : categoryLabels[value].en,
                      )
                      .join(" / ")}
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "GPU 型号" : "GPU model"}</dt>
                  <dd>
                    {hasGPUResource
                      ? getNodeGPUModel(node) || (zh ? "未标注" : "Unlabeled")
                      : zh
                        ? "无 GPU"
                        : "No GPU"}
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "端设备型号" : "Device model"}</dt>
                  <dd>
                    {deviceResourceKeys.length > 0
                      ? getNodeDeviceModel(node) ||
                        deviceResourceKeys
                          .map(deviceLabel)
                          .join(zh ? "、" : ", ")
                      : zh
                        ? "无端设备"
                        : "No device"}
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "内核版本" : "Kernel"}</dt>
                  <dd>{node.status?.nodeInfo?.kernelVersion ?? "—"}</dd>
                </div>
                <div>
                  <dt>{zh ? "创建时间" : "Created"}</dt>
                  <dd>{created}</dd>
                </div>
              </dl>
            </section>
          </aside>
        </div>
      </div>
      {!serviceOnly && (
        <section className="node-worker-panel">
          <div className="worker-panel-head">
            <div>
              <span className="eyebrow">
                {zh ? "运行实例" : "Runtime instances"}
              </span>
              <h3>{zh ? "Worker 列表" : "Worker list"}</h3>
            </div>
            <span className="worker-total-count">
              {nodeWorkers.length} {zh ? "个 Worker" : "workers"}
            </span>
          </div>
          <NodeWorkerTable
            subjectID={subjectID}
            adminMode={adminMode}
            workers={nodeWorkers}
            copy={c}
            onTaskNavigate={onTaskNavigate}
          />
        </section>
      )}
      {showConditions && (
        <section className="node-insight-section node-conditions-section">
          <div className="node-insight-section-head">
            <div>
              <span>{zh ? "节点状态条件" : "Conditions"}</span>
              <small>
                {zh
                  ? "以条件类型、状态和原因表达当前节点结论；说明文本仅供诊断。"
                  : "Current node conclusions use condition type, status, and reason; messages are diagnostic only."}
              </small>
            </div>
          </div>
          {conditions.length === 0 ? (
            <p className="muted">
              {zh ? "尚未上报节点状态条件。" : "No conditions reported."}
            </p>
          ) : (
            <div className="node-conditions-table-wrap">
              <table className="node-conditions-table">
                <thead>
                  <tr>
                    <th>{zh ? "类型" : "Type"}</th>
                    <th>{zh ? "状态" : "Status"}</th>
                    <th>{zh ? "原因" : "Reason"}</th>
                    <th>{zh ? "说明" : "Message"}</th>
                    <th>{zh ? "最后转换" : "Last transition"}</th>
                  </tr>
                </thead>
                <tbody>
                  {conditions.map((condition) => (
                    <tr key={condition.type}>
                      <td>
                        <strong title={condition.type}>
                          {nodeConditionLabel(condition.type, zh)}
                        </strong>
                      </td>
                      <td>
                        <span
                          className={`node-condition-status ${condition.status.toLowerCase()}`}
                        >
                          {nodeConditionStatusLabel(condition.status, zh)}
                        </span>
                      </td>
                      <td>{nodeReasonLabel(condition.reason, zh) ?? "—"}</td>
                      <td>
                        {nodeConditionMessage(
                          condition.type,
                          condition.message,
                          zh,
                        ) || "—"}
                      </td>
                      <td
                        title={
                          condition.lastTransitionTime
                            ? formatChinaDateTime(condition.lastTransitionTime)
                            : undefined
                        }
                      >
                        {condition.lastTransitionTime
                          ? formatRelativeTime(condition.lastTransitionTime, zh)
                          : "—"}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}
    </>
  );
}

function NodeWorkerTable({
  subjectID,
  adminMode,
  workers,
  copy: c,
  onTaskNavigate,
}: {
  subjectID?: string;
  adminMode: boolean;
  workers: NodeWorker[];
  copy: Copy;
  onTaskNavigate?: (name: string) => void;
}) {
  const zh = c.nav.overview === "总览";
  const [expanded, setExpanded] = useState<string | null>(null);
  const [copied, setCopied] = useState<string | null>(null);
  const [sort, setSort] = useState<{
    key: "name" | "job" | "role" | "ip" | "requests" | "phase";
    direction: SortDirection;
  }>({ key: "name", direction: "asc" });
  const tableRef = useRef<HTMLDivElement>(null);
  const dragState = useRef({ active: false, x: 0, scrollLeft: 0 });
  const [dragging, setDragging] = useState(false);
  const [personal, setPersonal] =
    useState<Awaited<ReturnType<typeof sshKeysApi.directory>>>();
  useEffect(() => {
    if (hasAuthSession("admin")) return;
    const controller = new AbortController();
    sshKeysApi
      .directory(controller.signal)
      .then((result) => {
        if (!controller.signal.aborted) setPersonal(result);
      })
      .catch(() => {});
    return () => controller.abort();
  }, []);
  const [sshConfig, setSSHConfig] = useState<{
    sshJumpHost?: string;
    sshJumpPort?: string;
  }>({});
  useEffect(() => {
    systemConfigApi
      .get()
      .then((config) =>
        setSSHConfig({
          sshJumpHost: config.ssh?.jumpHost || config.sshJumpHost,
          sshJumpPort: config.ssh?.jumpPort || config.sshJumpPort,
        }),
      )
      .catch(() => setSSHConfig({}));
  }, []);
  const requestTextFor = useCallback(
    (worker: NodeWorker) =>
      Object.entries(worker.requests)
        .filter(
          ([key, value]) =>
            Number.parseFloat(String(value)) > 0 &&
            (/(^|[./-])gpu($|[./-])/i.test(key) ||
              key === "rlinf.io/device" ||
              key.startsWith("rlinf.io/device-")),
        )
        .map(([key, value]) => {
          if (/(^|[./-])gpu($|[./-])/i.test(key)) return `GPU ${value}`;
          const model = key.replace(/^rlinf\.io\/device-?/, "");
          return `${model || (zh ? "设备" : "Device")} ${value}`;
        })
        .filter(Boolean)
        .join(" · "),
    [zh],
  );
  const sortedWorkers = useMemo(
    () =>
      [...workers].sort((a, b) => {
        const value = (worker: NodeWorker) =>
          sort.key === "requests" ? requestTextFor(worker) : worker[sort.key];
        return compareSortValues(value(a), value(b), sort.direction);
      }),
    [workers, sort, requestTextFor],
  );
  const toggleSort = (key: typeof sort.key) =>
    setSort((current) => ({
      key,
      direction:
        current.key === key && current.direction === "asc" ? "desc" : "asc",
    }));
  const handlePointerDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.button !== 0 || !tableRef.current) return;
    const target = event.target as HTMLElement;
    if (target.closest("button, a, [role='button']")) return;
    dragState.current = {
      active: true,
      x: event.clientX,
      scrollLeft: tableRef.current.scrollLeft,
    };
    event.currentTarget.setPointerCapture(event.pointerId);
    setDragging(true);
  };
  const handlePointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!dragState.current.active || !tableRef.current) return;
    tableRef.current.scrollLeft =
      dragState.current.scrollLeft - (event.clientX - dragState.current.x);
  };
  const stopDragging = () => {
    dragState.current.active = false;
    setDragging(false);
  };
  if (workers.length === 0) {
    return (
      <div className="node-worker-empty">
        {zh ? "当前没有运行中的 Worker" : "No running workers"}
      </div>
    );
  }
  return (
    <div
      ref={tableRef}
      className={`node-worker-table-wrap worker-table worker-console-table worker-table-scroll${dragging ? " dragging" : ""}`}
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerUp={stopDragging}
      onPointerCancel={stopDragging}
    >
      <table className="node-worker-table">
        <thead>
          <tr>
            {(
              [
                ["name", zh ? "Worker 名称" : "Worker"],
                ["job", "Job"],
                ["role", zh ? "角色" : "Role"],
                ["ip", "IP"],
                ["requests", zh ? "GPU / 端设备" : "GPU / edge devices"],
                ["phase", zh ? "状态" : "Status"],
              ] as const
            ).map(([key, label]) => (
              <th key={key}>
                <SortButton
                  label={label}
                  active={sort.key === key}
                  direction={sort.direction}
                  onClick={() => toggleSort(key)}
                />
              </th>
            ))}
            <th>{zh ? "操作" : "Actions"}</th>
          </tr>
        </thead>
        <tbody>
          {sortedWorkers.map((worker) => {
            const terminalAllowed = canOpenWorkerTerminal(
              worker,
              subjectID,
              adminMode,
            );
            const requestText = requestTextFor(worker);
            const access = workerSSHAccess(
              worker.task,
              personal?.tenantID === worker.tenantID ? personal.keys : [],
            );
            const sshCommand =
              access?.ownerId &&
              workerSSHCommand(
                sshConfig.sshJumpHost,
                sshConfig.sshJumpPort,
                worker.tenantID,
                worker.name,
                access.ownerId,
                access.port,
              );
            const isExpanded = expanded === worker.id;
            return (
              <Fragment key={worker.id}>
                <tr>
                  <td>
                    <strong className="node-worker-name" title={worker.name}>
                      {worker.name}
                    </strong>
                  </td>
                  <td>
                    <button
                      className="plain-button node-worker-job-link"
                      disabled={worker.job === "—" || !onTaskNavigate}
                      onClick={() => onTaskNavigate?.(worker.job)}
                    >
                      {worker.job}
                    </button>
                  </td>
                  <td>{worker.role}</td>
                  <td>
                    <code>{worker.ip}</code>
                  </td>
                  <td>{requestText || (zh ? "未使用" : "Not used")}</td>
                  <td>
                    <StatusBadge phase={worker.phase as Phase} copy={c} />
                  </td>
                  <td>
                    <div className="worker-table-actions">
                      <button
                        className="icon-button worker-copy-ssh-icon"
                        disabled={!sshCommand}
                        title={zh ? "复制 SSH 命令" : "Copy SSH command"}
                        onClick={async () => {
                          if (!sshCommand) return;
                          if (!(await copyText(sshCommand))) return;
                          setCopied(worker.id);
                          window.setTimeout(() => setCopied(null), 1500);
                        }}
                      >
                        {copied === worker.id ? (
                          <Check size={15} />
                        ) : (
                          <KeyRound size={15} />
                        )}
                      </button>
                      <button
                        className="icon-button worker-terminal-icon"
                        disabled={!terminalAllowed}
                        title={
                          terminalAllowed
                            ? zh
                              ? "打开 WebTerminal"
                              : "Open WebTerminal"
                            : !worker.crName
                              ? zh
                                ? "WebTerminal 不可用"
                                : "WebTerminal unavailable"
                              : zh
                                ? "仅 Worker 创建者可打开 WebTerminal"
                                : "Only the Worker creator can open WebTerminal"
                        }
                        onClick={() => {
                          if (!terminalAllowed) return;
                          const params = new URLSearchParams({
                            job: worker.job,
                            worker: worker.crName,
                            status: worker.phase,
                          });
                          const terminalWindow = window.open(
                            `/terminal?${params.toString()}`,
                            "_blank",
                          );
                          if (terminalWindow) terminalWindow.opener = null;
                        }}
                      >
                        <TerminalSquare size={15} />
                      </button>
                      <button
                        className="icon-button"
                        title={zh ? "查看详情" : "View details"}
                        onClick={() =>
                          setExpanded(isExpanded ? null : worker.id)
                        }
                      >
                        <ChevronRight
                          size={15}
                          style={{
                            transform: isExpanded ? "rotate(90deg)" : "none",
                          }}
                        />
                      </button>
                    </div>
                  </td>
                </tr>
                {isExpanded && (
                  <tr className="worker-expanded-row node-worker-expanded">
                    <td colSpan={7}>
                      <div className="worker-detail-drawer">
                        <div className="worker-detail-head">
                          <div>
                            <span className="eyebrow">
                              {zh ? "Worker 详情" : "Worker details"}
                            </span>
                            <strong>{worker.name}</strong>
                          </div>
                          {sshCommand && (
                            <div className="worker-ssh-inline">
                              <KeyRound size={15} />
                              <code title={sshCommand}>{sshCommand}</code>
                              <button
                                className="icon-button"
                                onClick={async () => {
                                  if (!(await copyText(sshCommand))) return;
                                  setCopied(worker.id);
                                  window.setTimeout(
                                    () => setCopied(null),
                                    1500,
                                  );
                                }}
                                aria-label={
                                  zh ? "复制 SSH 地址" : "Copy SSH address"
                                }
                              >
                                {copied === worker.id ? (
                                  <Check size={15} />
                                ) : (
                                  <CopyIcon size={15} />
                                )}
                              </button>
                            </div>
                          )}
                        </div>
                        <div className="worker-detail-grid">
                          <div>
                            <span>{zh ? "集群" : "Cluster"}</span>
                            <strong>{worker.cluster}</strong>
                          </div>
                          <div>
                            <span>{zh ? "角色" : "Role"}</span>
                            <strong>{worker.role}</strong>
                          </div>
                          <div>
                            <span>{zh ? "节点" : "Node"}</span>
                            <strong>{worker.node}</strong>
                          </div>
                          <div>
                            <span>{zh ? "申请 GPU" : "GPU request"}</span>
                            <strong>
                              {requestText || (zh ? "未使用" : "Not used")}
                            </strong>
                          </div>
                        </div>
                        <div className="pod-subtable">
                          <table>
                            <thead>
                              <tr>
                                <th>{zh ? "实例名称" : "Worker name"}</th>
                                <th>Job</th>
                                <th>{zh ? "实例 IP" : "Worker IP"}</th>
                                <th>{zh ? "网络域" : "Domain"}</th>
                                <th>{zh ? "状态" : "Status"}</th>
                              </tr>
                            </thead>
                            <tbody>
                              <tr>
                                <td>
                                  <code className="inline-code">
                                    {worker.name}
                                  </code>
                                </td>
                                <td>{worker.job}</td>
                                <td>{worker.ip}</td>
                                <td>
                                  {worker.domain ? (
                                    <span
                                      className="pod-subtable-truncated"
                                      title={worker.domain}
                                    >
                                      <Network size={13} />
                                      <span>{worker.domain}</span>
                                    </span>
                                  ) : (
                                    "—"
                                  )}
                                </td>
                                <td>
                                  <StatusBadge
                                    phase={worker.phase as Phase}
                                    copy={c}
                                  />
                                </td>
                              </tr>
                            </tbody>
                          </table>
                        </div>
                      </div>
                    </td>
                  </tr>
                )}
              </Fragment>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
import {
  nodesApi,
  podsApi,
  systemConfigApi,
  tasksApi,
  sshKeysApi,
} from "../backend";
