import { NodeDetailAllocation } from "./NodeAllocation";
import { useEffect, useMemo, useState } from "react";
import {
  Activity,
  Ban,
  CloudCog,
  MapPin,
  Network,
  Pencil,
  RefreshCw,
  Save,
  Server,
  Settings,
} from "lucide-react";
import { type Phase } from "../data";
import { type Copy } from "../i18n";
import { type CRDNode, type NodeCategory } from "../types";
import {
  categoryLabels,
  getNodeCategories,
  getNodeDeviceModel,
  getNodeGPUModel,
  getNodeLocation,
  getNodeRegion,
} from "../utils/nodes";
import { buildNodeWorkloads } from "../utils/nodeWorkloads";
import { nodeOverviewCounts } from "../utils/nodeState";
import { nodeBatchError } from "../utils/nodeBatchMetadata";
import { useAutoRefresh } from "../hooks";
import { MetricCard, RefreshOverlay, StatusBadge } from "../components/shared";
import { NodeResourceBrowser } from "../components/NodeResourceBrowser";
import { ClusterDetailReal, NodeDetailReal } from "../pages/Clusters";
import {
  NodeManagementProperties,
  NodeDataPlaneMetadata,
} from "../components/NodeMetadata";
import { NodeEditorDialog } from "../components/NodeEditorDialog";
import { canLeaveEnrollment } from "../utils/enrollmentNavigation";
import {
  assertSameNode,
  managementValue,
  resolveNodeCategories,
} from "../utils/nodeMetadata";
import { useConfirm } from "../components/ConfirmDialog";

type BatchMetadataField =
  "location" | "region" | "categories" | "gpu" | "device";

// Node names are only unique within a namespace, and the admin list spans
// namespaces, so drafts and saves must be keyed by namespace/name.
const nodeKey = (node: CRDNode) =>
  `${node.metadata.namespace ?? ""}/${node.metadata.name}`;
const errorText = (error: unknown) =>
  error instanceof Error ? error.message : String(error);

export function ClustersOverviewAdminPage({ copy: c }: { copy: Copy }) {
  const zh = c.nav.overview === "总览";
  const [nodes, setNodes] = useState<CRDNode[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const [selectedClusterNs, setSelectedClusterNs] = useState<string | null>(
    null,
  );

  const fetchNodes = async (isInitial = true) => {
    if (isInitial) setLoading(true);
    setError("");
    try {
      setNodes(await nodesApi.list());
    } catch (e) {
      if (isInitial) setNodes([]);
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };

  useAutoRefresh(fetchNodes, 10000);

  const handleRefresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await fetchNodes(false);
    } finally {
      setRefreshing(false);
    }
  };

  const clustersList = useMemo(() => {
    const map = new Map<string, CRDNode[]>();
    for (const n of nodes) {
      const ns = n.metadata.namespace ?? "default";
      if (!map.has(ns)) map.set(ns, []);
      map.get(ns)!.push(n);
    }
    return Array.from(map.entries()).sort((a, b) => a[0].localeCompare(b[0]));
  }, [nodes]);

  const selectedCluster =
    clustersList.find(([ns]) => ns === selectedClusterNs) ?? clustersList[0];
  const selectedClusterNodes = selectedCluster?.[1] ?? [];

  const onlineClusters = clustersList.filter(([, nsNodes]) =>
    nsNodes.some((n) => n.status?.phase === "Online"),
  ).length;
  const totalNodes = nodes.length;

  const categoryCounts = useMemo(() => {
    const counts: Record<NodeCategory, number> = {
      cloud: 0,
      edge: 0,
      robot: 0,
      unknown: 0,
    };
    for (const n of nodes) {
      getNodeCategories(n).forEach((category) => counts[category]++);
    }
    return counts;
  }, [nodes]);

  if (loading) {
    return (
      <div className="page-content resource-page cluster-page">
        <div className="section-heading">
          <div>
            <span className="eyebrow">
              <Network size={13} />
              {zh ? "资源纳管" : "Managed resources"}
            </span>
            <h2>{zh ? "集群概览" : "Clusters Overview"}</h2>
            <p>
              {zh
                ? "按命名空间（集群）分组查看所有已纳管节点。"
                : "View all managed nodes grouped by namespace (cluster)."}
            </p>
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
            <span className="eyebrow">
              <Network size={13} />
              {zh ? "资源纳管" : "Managed resources"}
            </span>
            <h2>{zh ? "集群概览" : "Clusters Overview"}</h2>
            <p>
              {zh
                ? "按命名空间（集群）分组查看所有已纳管节点。"
                : "View all managed nodes grouped by namespace (cluster)."}
            </p>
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

  return (
    <div
      className={`page-content resource-page cluster-page refreshable-region page-refresh-region${refreshing ? " is-refreshing" : ""}`}
      aria-busy={refreshing}
    >
      <div className="section-heading">
        <div>
          <span className="eyebrow">
            <Network size={13} />
            {zh ? "资源纳管" : "Managed resources"}
          </span>
          <h2>{zh ? "集群概览" : "Clusters Overview"}</h2>
          <p>
            {zh
              ? "按命名空间（集群）分组查看所有已纳管节点。"
              : "View all managed nodes grouped by namespace (cluster)."}
          </p>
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
          {refreshing ? (zh ? "刷新中..." : "Refreshing...") : c.common.refresh}
        </button>
      </div>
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
          note={`${nodes.filter((n) => n.status?.phase === "Online").length} ${c.status.Online}`}
        />
        <MetricCard
          icon={CloudCog}
          tone="violet"
          label={zh ? "节点分类" : "Categories"}
          value={`${categoryCounts.cloud} / ${categoryCounts.edge} / ${categoryCounts.robot}`}
          note={zh ? "云 / 端 / 真机" : "Cloud / Edge / Robot"}
        />
        <MetricCard
          icon={Activity}
          tone="orange"
          label={zh ? "未知类型" : "Unknown"}
          value={`${categoryCounts.unknown}`}
          note={zh ? "未设置分类标签" : "No category label"}
        />
      </section>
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
      <section className="panel cluster-list-panel">
        <div className="panel-title">
          <div>
            <span>{zh ? "集群列表" : "Cluster List"}</span>
            <h3>{zh ? "集群整体情况" : "Cluster Overview"}</h3>
          </div>
        </div>
        <div className="cluster-card-grid">
          {clustersList.map(([ns, nsNodes]) => {
            const onlineCount = nsNodes.filter(
              (n) => n.status?.phase === "Online",
            ).length;
            const phase: Phase = onlineCount > 0 ? "Online" : "Offline";
            return (
              <button
                key={ns}
                className={
                  selectedCluster?.[0] === ns
                    ? "cluster-card selected"
                    : "cluster-card"
                }
                onClick={() => setSelectedClusterNs(ns)}
              >
                <div className="cluster-card-head">
                  <span className="cloud">
                    <CloudCog size={18} />
                  </span>
                  <StatusBadge phase={phase} copy={c} />
                </div>
                <strong>{ns}</strong>
                <small>
                  {nsNodes.length} {zh ? "节点" : "nodes"}
                </small>
                <div className="cluster-loads">
                  <i>
                    <b
                      style={{
                        width: `${nsNodes.length > 0 ? (onlineCount / nsNodes.length) * 100 : 0}%`,
                      }}
                    />
                  </i>
                </div>
                <div className="cluster-card-foot">
                  <span>
                    {onlineCount} / {nsNodes.length} {zh ? "在线" : "online"}
                  </span>
                </div>
              </button>
            );
          })}
        </div>
      </section>
      <RefreshOverlay
        visible={refreshing}
        label={zh ? "正在刷新集群概览" : "Refreshing cluster overview"}
      />
    </div>
  );
}

export function AdminPage({
  copy: c,
  selectedNode,
  onNavigate,
}: {
  copy: Copy;
  selectedNode: string;
  onNavigate: (sub?: string) => void;
}) {
  const zh = c.nav.overview === "总览";
  const { confirm: ask, confirmDialog } = useConfirm(zh);
  const [nodes, setNodes] = useState<CRDNode[]>([]);
  const [nodeWorkloads, setNodeWorkloads] = useState<
    Record<string, { jobs: string[]; workers: number }>
  >({});
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const [cordoningNode, setCordoningNode] = useState<string | null>(null);
  const [selectedNodeKeys, setSelectedNodeKeys] = useState<Set<string>>(
    new Set(),
  );
  const [batchScheduling, setBatchScheduling] = useState(false);
  const [batchOpen, setBatchOpen] = useState(false);
  const [batchLocation, setBatchLocation] = useState("");
  const [batchRegion, setBatchRegion] = useState("");
  const [batchGPUModel, setBatchGPUModel] = useState("");
  const [batchDeviceModel, setBatchDeviceModel] = useState("");
  const [batchCategories, setBatchCategories] = useState<NodeCategory[]>([]);
  const [batchFields, setBatchFields] = useState<Set<BatchMetadataField>>(
    new Set(),
  );
  const [batchMixedFields, setBatchMixedFields] = useState<
    Set<BatchMetadataField>
  >(new Set());
  const [batchSaving, setBatchSaving] = useState(false);
  const [batchTargets, setBatchTargets] = useState<CRDNode[]>([]);
  const [batchResults, setBatchResults] = useState<
    { key: string; ok: boolean; message: string }[]
  >([]);
  const [batchPreview, setBatchPreview] = useState(false);
  const batchComplete =
    batchResults.length > 0 && batchResults.every((result) => result.ok);
  const closeBatchEditor = async () => {
    if (batchSaving) return;
    const partialFailure =
      batchResults.length > 0 && batchResults.some((result) => !result.ok);
    if (
      !batchComplete &&
      ((batchFields.size > 0 && !batchResults.length) || partialFailure) &&
      !(await ask({
        message: partialFailure
          ? zh
            ? "已成功的节点修改会保留，未重试的失败项不会自动重试。确认关闭？"
            : "Successful node changes stay saved; failed items are not retried automatically. Close anyway?"
          : zh
            ? "放弃批量编辑？"
            : "Discard batch changes?",
        confirmLabel: zh
          ? partialFailure
            ? "关闭"
            : "放弃修改"
          : partialFailure
            ? "Close"
            : "Discard",
        danger: !partialFailure,
      }))
    )
      return;
    setBatchOpen(false);
  };
  const [removingNode, setRemovingNode] = useState<string | null>(null);
  const [drainingNode, setDrainingNode] = useState<string | null>(null);
  const [nodeTab, setNodeTab] = useState<
    "overview" | "management" | "metadata"
  >("overview");
  useEffect(() => setNodeTab("overview"), [selectedNode]);

  const fetchNodes = async (isInitial = true) => {
    if (isInitial) setLoading(true);
    setError("");
    try {
      setNodes(await nodesApi.list());
    } catch (e) {
      if (isInitial) setNodes([]);
      setError(e instanceof Error ? e.message : String(e));
    }
    // The Pod and Task mirrors only enrich the display; their failure must not
    // hide the Nodes themselves.
    try {
      const [tasks, pods] = await Promise.all([
        tasksApi.list(),
        podsApi.list(),
      ]);
      setNodeWorkloads(buildNodeWorkloads(tasks, pods));
    } catch (e) {
      setNodeWorkloads({});
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };

  useAutoRefresh(fetchNodes, 10000);

  const handleRefresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await fetchNodes(false);
    } finally {
      setRefreshing(false);
    }
  };

  const toggleCordon = async (node: CRDNode) => {
    const willCordon = !node.spec.unschedulable;
    if (
      !(await ask({
        message: willCordon
          ? zh
            ? `确认对节点“${node.metadata.name}”执行暂停调度吗？执行后将停止把新的 RLark 任务调度到该节点，节点上的其他工作负载不受影响，已运行任务也不会被终止。`
            : `Pause scheduling on node "${node.metadata.name}"? New RLark tasks will stop being scheduled to it. Other workloads on the node are unaffected and running tasks remain active.`
          : zh
            ? `确认对节点“${node.metadata.name}”执行恢复调度吗？仅允许调度新任务；被排空停止的任务仍需显式启动其 Job。`
            : `Resume scheduling on node "${node.metadata.name}"? This only allows new tasks; drained workloads still require explicitly starting their Job.`,
        confirmLabel: zh ? "确认" : "Confirm",
        danger: willCordon,
      }))
    )
      return;
    setCordoningNode(nodeKey(node));
    setError("");
    try {
      if (willCordon) {
        await nodesApi.patch(
          node.metadata.name,
          { spec: { unschedulable: true } },
          node.metadata.namespace ?? "",
        );
      } else {
        // 恢复调度: uncordon 会置 unschedulable=false 并取消 Drain 操作；但被排空
        // 停止的任务保持 suspended（node-drain-stopped 标记保留），需运维显式
        // 启动其 Job 才会恢复运行。
        await nodesApi.uncordon(
          node.metadata.name,
          node.metadata.namespace ?? "",
        );
      }
      setNodes((prev) =>
        prev.map((n) =>
          nodeKey(n) === nodeKey(node) && n.metadata.uid === node.metadata.uid
            ? {
                ...n,
                spec: {
                  ...n.spec,
                  unschedulable: !node.spec.unschedulable,
                },
              }
            : n,
        ),
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setCordoningNode(null);
    }
  };

  const unmanageNode = async (node: CRDNode) => {
    if (
      !(await ask({
        message: zh
          ? `确认取消纳管节点"${node.metadata.name}"？该节点的 RLark Node 资源将被删除，agent 不再为其上报状态。此操作不会删除 K8s 节点或其中的运行任务。`
          : `Unmanage node "${node.metadata.name}"? The RLark Node resource will be removed and the agent will stop reporting status. This will not delete the K8s node or running tasks.`,
        confirmLabel: zh ? "取消纳管" : "Unmanage",
        danger: true,
      }))
    )
      return;
    setRemovingNode(nodeKey(node));
    setError("");
    try {
      await nodesApi.remove(node.metadata.name, node.metadata.namespace);
      setNodes((prev) =>
        prev.filter(
          (n) =>
            nodeKey(n) !== nodeKey(node) ||
            n.metadata.uid !== node.metadata.uid,
        ),
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setRemovingNode(null);
    }
  };

  const drainNode = async (node: CRDNode) => {
    if (
      !(await ask({
        message: zh
          ? `确认对节点"${node.metadata.name}"执行排空？将暂停节点调度并停止已证明归属的 RLark 任务；不会自动迁移任务，后续需显式启动其 Job。`
          : `Drain node "${node.metadata.name}"? This pauses scheduling and stops proven-owned RLark workloads. It does not automatically migrate them; explicitly start their Job afterwards.`,
        confirmLabel: zh ? "排空" : "Drain",
        danger: true,
      }))
    )
      return;
    setDrainingNode(nodeKey(node));
    setError("");
    try {
      const resp = await nodesApi.drain(
        node.metadata.name,
        node.metadata.namespace ?? "",
      );
      const updated = resp.data;
      if (updated) {
        setNodes((prev) =>
          prev.map((n) =>
            nodeKey(n) === nodeKey(node) && n.metadata.uid === node.metadata.uid
              ? updated
              : n,
          ),
        );
      } else {
        await fetchNodes(false);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setDrainingNode(null);
    }
  };

  const undrainNode = async (node: CRDNode) => {
    if (
      !(await ask({
        message: zh
          ? `确认取消节点"${node.metadata.name}"的排空请求？`
          : `Cancel the drain request for node "${node.metadata.name}"?`,
        confirmLabel: zh ? "取消排空" : "Undrain",
      }))
    )
      return;
    setDrainingNode(nodeKey(node));
    setError("");
    try {
      const resp = await nodesApi.undrain(
        node.metadata.name,
        node.metadata.namespace ?? "",
      );
      const updated = resp.data;
      if (updated) {
        setNodes((prev) =>
          prev.map((n) =>
            nodeKey(n) === nodeKey(node) && n.metadata.uid === node.metadata.uid
              ? updated
              : n,
          ),
        );
      } else {
        await fetchNodes(false);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setDrainingNode(null);
    }
  };

  const saveBatchMetadata = async () => {
    if (batchSaving) return;
    const failed = new Set(
      batchResults.filter((result) => !result.ok).map((result) => result.key),
    );
    const selectedNodes = batchTargets.filter(
      (node) => !batchResults.length || failed.has(nodeKey(node)),
    );
    if (selectedNodes.length === 0) return;
    if (batchFields.size === 0) {
      setError(zh ? "请至少启用一个批量设置字段" : "Enable at least one field");
      return;
    }
    setBatchSaving(true);
    setError("");
    try {
      const results = await Promise.allSettled(
        selectedNodes.map(async (node) => {
          const current = await nodesApi.get(node.metadata.name, {
            namespace: node.metadata.namespace,
          });
          assertSameNode(node, current);
          const original = current.metadata.annotations ?? {};
          const annotations: Record<string, string | null> = {};
          if (batchFields.has("location")) {
            annotations["rlark.io/city"] = batchLocation.trim();
          }
          if (batchFields.has("region")) {
            annotations["rlark.io/region"] = batchRegion.trim();
          }
          if (batchFields.has("categories")) {
            const categories = new Set(batchCategories);
            for (const category of [
              "cloud",
              "edge",
              "robot",
            ] as NodeCategory[]) {
              annotations[`rlark.io/node-category-${category}`] =
                categories.has(category) ? "true" : "false";
            }
          }
          if (batchFields.has("gpu")) {
            annotations["rlark.io/gpu-model"] = batchGPUModel.trim();
          }
          if (batchFields.has("device")) {
            annotations["rlark.io/device-model"] = batchDeviceModel.trim();
          }
          // Only enabled management fields change; preserve explicit emptiness
          // and leave data-plane metadata untouched.
          const patch: Record<string, string | null> = {};
          for (const [key, value] of Object.entries(annotations)) {
            if (original[key] === value) continue; // Also recover an uncertain successful write.
            if (original[key] !== node.metadata.annotations?.[key])
              throw new Error(
                `${node.metadata.name}: management property changed; reopen the editor`,
              );
            if (value !== null || original[key] !== undefined) {
              patch[key] = value;
            }
          }
          if (Object.keys(patch).length === 0) return;
          try {
            await nodesApi.patch(
              node.metadata.name,
              {
                metadata: {
                  uid: current.metadata.uid,
                  resourceVersion: current.metadata.resourceVersion,
                  annotations: patch,
                },
              },
              node.metadata.namespace ?? "",
            );
          } catch (error) {
            throw new Error(`${node.metadata.name}: ${errorText(error)}`);
          }
        }),
      );
      const nextResults = selectedNodes.map((node, index) => ({
        key: nodeKey(node),
        ok: results[index].status === "fulfilled",
        message:
          results[index].status === "rejected"
            ? errorText((results[index] as PromiseRejectedResult).reason)
            : zh
              ? "已保存"
              : "Saved",
      }));
      setBatchResults((previous) => [
        ...previous.filter(
          (item) => !nextResults.some((result) => result.key === item.key),
        ),
        ...nextResults,
      ]);
      setSelectedNodeKeys(
        new Set(
          nextResults
            .filter((result) => !result.ok)
            .map((result) => result.key),
        ),
      );
      await fetchNodes(false);
      const partialError = nodeBatchError(results, zh);
      if (partialError) {
        setError(partialError);
        return;
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBatchSaving(false);
    }
  };

  const openBatchEditor = () => {
    const selected = nodes.filter((node) =>
      selectedNodeKeys.has(
        `${node.metadata.namespace ?? ""}/${node.metadata.name}`,
      ),
    );
    if (selected.length === 0) {
      setSelectedNodeKeys(new Set());
      setError(
        zh
          ? "所选节点已不在当前列表中，请重新选择。"
          : "Selected nodes are no longer in the current list; select them again.",
      );
      return;
    }
    const mixed = new Set<BatchMetadataField>();
    const commonValue = (field: BatchMetadataField, values: string[]) => {
      if (values.length > 0 && values.every((value) => value === values[0])) {
        return values[0];
      }
      mixed.add(field);
      return "";
    };
    setBatchLocation(commonValue("location", selected.map(getNodeLocation)));
    setBatchRegion(commonValue("region", selected.map(getNodeRegion)));
    setBatchGPUModel(commonValue("gpu", selected.map(getNodeGPUModel)));
    setBatchDeviceModel(
      commonValue("device", selected.map(getNodeDeviceModel)),
    );
    const categoryResolutions = selected.map(resolveNodeCategories);
    const invalidCategories = categoryResolutions.some(
      (resolution) => resolution.error,
    );
    const categorySets = categoryResolutions.map(
      (resolution) => resolution.categories,
    );
    const sameCategories =
      !invalidCategories &&
      categorySets.length > 0 &&
      categorySets.every(
        (categories) => categories.join(",") === categorySets[0].join(","),
      );
    if (!sameCategories) mixed.add("categories");
    setBatchCategories(sameCategories ? categorySets[0] : []);
    setBatchMixedFields(mixed);
    setBatchFields(new Set());
    setBatchTargets(selected);
    setBatchResults([]);
    setBatchPreview(false);
    setBatchOpen(true);
  };

  const toggleBatchField = (field: BatchMetadataField) => {
    setBatchFields((current) => {
      const next = new Set(current);
      if (next.has(field)) next.delete(field);
      else next.add(field);
      return next;
    });
  };

  const updateSelectedScheduling = async (unschedulable: boolean) => {
    const selectedNodes = nodes.filter((node) =>
      selectedNodeKeys.has(
        `${node.metadata.namespace ?? ""}/${node.metadata.name}`,
      ),
    );
    if (selectedNodes.length === 0) return;
    const action = unschedulable
      ? zh
        ? "暂停调度"
        : "pause scheduling"
      : zh
        ? "恢复调度"
        : "resume scheduling";
    if (
      !(await ask({
        message: zh
          ? `确认批量${action} ${selectedNodes.length} 个节点吗？`
          : `Confirm ${action} for ${selectedNodes.length} nodes?`,
        confirmLabel: zh ? "确认" : "Confirm",
        danger: unschedulable,
      }))
    )
      return;
    setBatchScheduling(true);
    setError("");
    try {
      const results = await Promise.allSettled(
        selectedNodes.map(async (node) => {
          try {
            await nodesApi.patch(
              node.metadata.name,
              { spec: { unschedulable } },
              node.metadata.namespace ?? "",
            );
          } catch (error) {
            throw new Error(`${node.metadata.name}: ${errorText(error)}`);
          }
        }),
      );
      const successfulKeys = new Set(
        selectedNodes
          .filter((_, index) => results[index].status === "fulfilled")
          .map(nodeKey),
      );
      setNodes((current) =>
        current.map((node) =>
          successfulKeys.has(
            `${node.metadata.namespace ?? ""}/${node.metadata.name}`,
          )
            ? { ...node, spec: { ...node.spec, unschedulable } }
            : node,
        ),
      );
      setError(nodeBatchError(results, zh) ?? "");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBatchScheduling(false);
    }
  };

  // Canonical links include namespace. Legacy name-only links resolve only
  // when unambiguous; never silently select a different scope.
  const selectedMatches = nodes.filter((n) =>
    selectedNode.includes("/")
      ? nodeKey(n) === selectedNode
      : n.metadata.name === selectedNode,
  );
  const selectedNodeObj =
    selectedMatches.length === 1 ? selectedMatches[0] : null;

  // Reset the detail-page container's scrollTop only when the selected node
  // changes. The node detail view is rendered inside an
  // `overflow: hidden auto` container; browser scroll-restore (and any prior
  // interaction that left the container scrolled) would otherwise hide the
  // top action bar (Cordon, Manage labels, Back button) below the viewport.
  // Do not depend on selectedNodeObj: the periodic refresh replaces the node
  // objects, and that must not reset the user's scroll position.
  useEffect(() => {
    if (!selectedNode) return;
    const container = document.querySelector(".node-detail-page");
    if (container) container.scrollTop = 0;
  }, [selectedNode]);

  const nodeOverview = {
    ...nodeOverviewCounts(nodes),
    clusters: new Set(nodes.map((node) => node.metadata.namespace ?? "default"))
      .size,
  };

  if (selectedNode && !selectedNodeObj) {
    return (
      <div className="page-content resource-page node-detail-page">
        <button
          className="plain-button back-button"
          onClick={() => onNavigate()}
        >
          {zh ? "返回节点列表" : "Back to nodes"}
        </button>
        <section className="panel node-properties-panel">
          <h2>
            {loading
              ? zh
                ? "正在加载节点…"
                : "Loading node…"
              : selectedMatches.length > 1
                ? zh
                  ? "节点名称不唯一"
                  : "Ambiguous node name"
                : zh
                  ? "节点不可用"
                  : "Node unavailable"}
          </h2>
          <p>
            {error ||
              (zh
                ? "请从节点列表选择带有明确集群范围的节点。"
                : "Select a node with an explicit cluster scope from the list.")}
          </p>
          <button
            className="secondary-button"
            disabled={refreshing}
            onClick={() => void handleRefresh()}
          >
            {zh ? "刷新" : "Refresh"}
          </button>
        </section>
        {confirmDialog}
      </div>
    );
  }
  if (selectedNodeObj) {
    return (
      <div className="page-content resource-page node-detail-page">
        <div className="section-heading">
          <div>
            <button
              className="plain-button back-button"
              onClick={() => onNavigate()}
            >
              ← {zh ? "返回节点列表" : "Back"}
            </button>
            <span className="eyebrow">
              <Settings size={13} />
              {zh ? "节点详情" : "Node Detail"}
            </span>
            <h2>
              {selectedNodeObj.spec.identity?.id ||
                selectedNodeObj.metadata.name}
            </h2>
          </div>
          <button
            className="secondary-button"
            disabled={[cordoningNode, drainingNode, removingNode].some(
              (pending) => pending === nodeKey(selectedNodeObj),
            )}
            onClick={() => void toggleCordon(selectedNodeObj)}
          >
            {selectedNodeObj.spec.unschedulable
              ? zh
                ? "恢复调度"
                : "Resume scheduling"
              : zh
                ? "暂停调度"
                : "Pause scheduling"}
          </button>
        </div>
        {error && (
          <p role="alert" className="cert-error">
            {error}
          </p>
        )}
        <div
          className="sub-tabs resource-section-tabs"
          role="tablist"
          aria-label={zh ? "节点详情分区" : "Node sections"}
        >
          {(
            [
              ["overview", zh ? "概览" : "Overview"],
              ["management", zh ? "管理属性" : "Management properties"],
              ["metadata", zh ? "数据面元数据" : "Data-plane metadata"],
            ] as [typeof nodeTab, string][]
          ).map(([id, label]) => (
            <button
              key={id}
              role="tab"
              id={`node-tab-${id}`}
              className={nodeTab === id ? "active" : ""}
              aria-selected={nodeTab === id}
              aria-controls={`node-panel-${id}`}
              onClick={() => {
                if (canLeaveEnrollment()) setNodeTab(id);
              }}
            >
              {label}
            </button>
          ))}
        </div>
        <div
          role="tabpanel"
          id={`node-panel-${nodeTab}`}
          aria-labelledby={`node-tab-${nodeTab}`}
        >
          {nodeTab === "overview" && (
            <>
              <NodeDetailAllocation node={selectedNodeObj} zh={zh} />
              <NodeDetailReal
                adminMode
                node={selectedNodeObj}
                copy={c}
                showConditions
              />
            </>
          )}
          {nodeTab === "management" && (
            <NodeManagementProperties
              key={nodeKey(selectedNodeObj)}
              node={selectedNodeObj}
              zh={zh}
              onSaved={() => void handleRefresh()}
            />
          )}
          {nodeTab === "metadata" && (
            <NodeDataPlaneMetadata
              key={nodeKey(selectedNodeObj)}
              node={selectedNodeObj}
              zh={zh}
              onSaved={() => void handleRefresh()}
            />
          )}
        </div>
        {confirmDialog}
      </div>
    );
  }

  return (
    <div className="page-content resource-page admin-node-management-page">
      <div className="section-heading admin-node-page-heading">
        <div>
          <span className="eyebrow">
            <Settings size={13} />
            {zh ? "运维管理" : "Admin"}
          </span>
          <h2>{zh ? "节点管理" : "Node Management"}</h2>
          <p>
            {zh
              ? "统一查看各类节点，进入详情后管理调度状态与节点标签。"
              : "Browse every node type in one list, then manage scheduling and labels in details."}
          </p>
        </div>
        <div
          className="admin-node-list-actions"
          aria-label={zh ? "节点批量操作" : "Node batch actions"}
        >
          <button
            className="secondary-button danger"
            disabled={selectedNodeKeys.size === 0 || batchScheduling}
            onClick={() => updateSelectedScheduling(true)}
          >
            <Ban size={15} />
            {zh ? "批量暂停调度" : "Pause Schedule"}
          </button>
          <button
            className="secondary-button"
            disabled={selectedNodeKeys.size === 0 || batchScheduling}
            onClick={() => updateSelectedScheduling(false)}
          >
            {zh ? "批量恢复调度" : "Resume Schedule"}
          </button>
          {selectedNodeKeys.size > 0 && (
            <button
              className="primary-button"
              disabled={selectedNodeKeys.size === 0 || batchSaving}
              onClick={openBatchEditor}
            >
              <Pencil size={15} />
              {zh
                ? `批量设置 (${selectedNodeKeys.size})`
                : `Batch edit (${selectedNodeKeys.size})`}
            </button>
          )}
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
      </div>

      <div
        className="admin-node-overview"
        aria-label={zh ? "节点概况" : "Node overview"}
      >
        <div>
          <span className="admin-node-overview-icon total">
            <Server size={16} />
          </span>
          <small>{zh ? "全部节点" : "Total nodes"}</small>
          <strong>{nodes.length}</strong>
        </div>
        <div>
          <span className="admin-node-overview-icon online">
            <Activity size={16} />
          </span>
          <small>{zh ? "在线节点" : "Online"}</small>
          <strong>{nodeOverview.online}</strong>
        </div>
        <div>
          <span className="admin-node-overview-icon ready">
            <CloudCog size={16} />
          </span>
          <small>{zh ? "允许调度" : "Schedulable"}</small>
          <strong>{nodeOverview.schedulable}</strong>
        </div>
        <div>
          <span className="admin-node-overview-icon clusters">
            <Network size={16} />
          </span>
          <small>{zh ? "所属集群" : "Clusters"}</small>
          <strong>{nodeOverview.clusters}</strong>
        </div>
      </div>

      {error && (
        <div className="cert-error" style={{ marginBottom: 12 }}>
          {error}
        </div>
      )}

      {batchOpen && (
        <NodeEditorDialog
          title={zh ? "批量编辑管理属性" : "Batch edit properties"}
          closeLabel={zh ? "关闭" : "Close"}
          pending={batchSaving}
          dirty={!batchComplete && batchFields.size > 0}
          onClose={() => void closeBatchEditor()}
          actions={
            <div className="admin-node-batch-actions">
              <span>
                {zh
                  ? batchResults.length
                    ? `成功 ${batchResults.filter((result) => result.ok).length} · 失败 ${batchResults.filter((result) => !result.ok).length}`
                    : `将修改 ${batchFields.size} 项属性 · ${batchTargets.length} 个节点`
                  : batchResults.length
                    ? `Succeeded ${batchResults.filter((result) => result.ok).length} · Failed ${batchResults.filter((result) => !result.ok).length}`
                    : `${batchFields.size} properties · ${batchTargets.length} nodes`}
              </span>
              <button
                className="secondary-button"
                disabled={batchSaving}
                onClick={() => void closeBatchEditor()}
              >
                {batchResults.length
                  ? zh
                    ? "关闭"
                    : "Close"
                  : zh
                    ? "取消"
                    : "Cancel"}
              </button>
              {batchPreview && !batchResults.length && (
                <button
                  className="secondary-button"
                  disabled={batchSaving}
                  onClick={() => setBatchPreview(false)}
                >
                  {zh ? "返回编辑" : "Back to edit"}
                </button>
              )}
              <button
                className="primary-button"
                hidden={
                  batchResults.length > 0 &&
                  batchResults.every((result) => result.ok)
                }
                disabled={
                  batchSaving ||
                  batchFields.size === 0 ||
                  (batchResults.length > 0 &&
                    batchResults.every((result) => result.ok))
                }
                onClick={() => {
                  if (!batchPreview) setBatchPreview(true);
                  else void saveBatchMetadata();
                }}
              >
                <Save size={15} />
                {batchSaving
                  ? zh
                    ? "保存中…"
                    : "Saving…"
                  : batchResults.length
                    ? zh
                      ? "仅重试失败项"
                      : "Retry failed only"
                    : batchPreview
                      ? zh
                        ? "确认应用"
                        : "Confirm apply"
                      : zh
                        ? "预览变更"
                        : "Preview changes"}
              </button>
            </div>
          }
        >
          <section className="admin-node-batch-panel">
            <div className="admin-node-batch-head">
              <div>
                <span className="eyebrow">
                  {zh ? "批量标注" : "Batch metadata"}
                </span>
                <strong>
                  {zh
                    ? `已选择 ${batchTargets.length} 个节点`
                    : `${batchTargets.length} nodes selected`}
                </strong>
                <small>
                  {zh
                    ? "仅修改已启用字段；清空保存显式空值。管理属性写入管理面 Annotation，不清理历史数据。失败时仅重试失败节点。"
                    : "Only enabled fields change; clearing saves an explicit empty value. Management annotations do not clean legacy data. Retry targets failed nodes only."}
                </small>
              </div>
            </div>
            {!batchPreview && (
              <fieldset
                disabled={batchSaving || batchResults.length > 0}
                className="admin-node-batch-fields"
              >
                <div
                  className={`admin-node-batch-field${batchFields.has("location") ? " active" : ""}`}
                >
                  <button
                    type="button"
                    className="admin-node-batch-field-toggle"
                    aria-pressed={batchFields.has("location")}
                    onClick={() => toggleBatchField("location")}
                  >
                    <span className="admin-node-batch-field-icon">
                      <MapPin size={16} />
                    </span>
                    <span>
                      <strong>{zh ? "地理位置" : "Location"}</strong>
                      <small>
                        {batchMixedFields.has("location")
                          ? zh
                            ? "当前存在多个值"
                            : "Multiple current values"
                          : batchLocation || (zh ? "当前未设置" : "Not set")}
                      </small>
                    </span>
                    <i>
                      {batchFields.has("location")
                        ? zh
                          ? "将修改"
                          : "Changing"
                        : zh
                          ? "保持原值"
                          : "Keep"}
                    </i>
                  </button>
                  <input
                    hidden={!batchFields.has("location")}
                    value={batchLocation}
                    onChange={(event) => setBatchLocation(event.target.value)}
                    placeholder={
                      batchMixedFields.has("location")
                        ? zh
                          ? "多个不同值"
                          : "Multiple values"
                        : zh
                          ? "例如：杭州市"
                          : "e.g. Hangzhou"
                    }
                  />
                  {batchFields.has("location") && (
                    <div className="admin-node-batch-examples">
                      <span>{zh ? "示例" : "Examples"}</span>
                      {["杭州市", "北京市", "上海市"].map((value) => (
                        <button
                          type="button"
                          key={value}
                          onClick={() => setBatchLocation(value)}
                        >
                          {value}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
                <div
                  className={`admin-node-batch-field${batchFields.has("region") ? " active" : ""}`}
                >
                  <button
                    type="button"
                    className="admin-node-batch-field-toggle"
                    aria-pressed={batchFields.has("region")}
                    onClick={() => toggleBatchField("region")}
                  >
                    <span className="admin-node-batch-field-icon">
                      <MapPin size={16} />
                    </span>
                    <span>
                      <strong>{zh ? "区域" : "Region"}</strong>
                      <small>
                        {batchMixedFields.has("region")
                          ? zh
                            ? "当前存在多个值"
                            : "Multiple current values"
                          : batchRegion || (zh ? "当前未设置" : "Not set")}
                      </small>
                    </span>
                    <i>
                      {batchFields.has("region")
                        ? zh
                          ? "将修改"
                          : "Changing"
                        : zh
                          ? "保持原值"
                          : "Keep"}
                    </i>
                  </button>
                  <input
                    hidden={!batchFields.has("region")}
                    value={batchRegion}
                    onChange={(event) => setBatchRegion(event.target.value)}
                    placeholder={
                      batchMixedFields.has("region")
                        ? zh
                          ? "多个不同值"
                          : "Multiple values"
                        : zh
                          ? "例如：华东一区"
                          : "e.g. east-1"
                    }
                  />
                  {batchFields.has("region") && (
                    <div className="admin-node-batch-examples">
                      <span>{zh ? "示例" : "Examples"}</span>
                      {["华东一区", "华北一区", "华南一区"].map((value) => (
                        <button
                          type="button"
                          key={value}
                          onClick={() => setBatchRegion(value)}
                        >
                          {value}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
                <div
                  className={`admin-node-batch-field${batchFields.has("categories") ? " active" : ""}`}
                >
                  <button
                    type="button"
                    className="admin-node-batch-field-toggle"
                    aria-pressed={batchFields.has("categories")}
                    onClick={() => toggleBatchField("categories")}
                  >
                    <span className="admin-node-batch-field-icon">
                      <Network size={16} />
                    </span>
                    <span>
                      <strong>{zh ? "节点分类" : "Node categories"}</strong>
                      <small>
                        {batchMixedFields.has("categories")
                          ? zh
                            ? "当前存在多个值"
                            : "Multiple current values"
                          : batchCategories.length
                            ? batchCategories
                                .map(
                                  (category) =>
                                    categoryLabels[category][zh ? "zh" : "en"],
                                )
                                .join(zh ? "、" : ", ")
                            : zh
                              ? "当前未设置"
                              : "Not set"}
                      </small>
                    </span>
                    <i>
                      {batchFields.has("categories")
                        ? zh
                          ? "将修改"
                          : "Changing"
                        : zh
                          ? "保持原值"
                          : "Keep"}
                    </i>
                  </button>
                  {batchFields.has("categories") && (
                    <>
                      <div
                        className="admin-node-category-chips"
                        role="group"
                        aria-label={zh ? "节点分类" : "Node category"}
                      >
                        {(["cloud", "edge", "robot"] as NodeCategory[]).map(
                          (category) => (
                            <button
                              type="button"
                              key={category}
                              className={
                                batchCategories.includes(category)
                                  ? "selected"
                                  : ""
                              }
                              aria-pressed={batchCategories.includes(category)}
                              onClick={() =>
                                setBatchCategories((current) =>
                                  current.includes(category)
                                    ? current.filter(
                                        (item) => item !== category,
                                      )
                                    : [...current, category],
                                )
                              }
                            >
                              {zh
                                ? category === "robot"
                                  ? "端真机"
                                  : categoryLabels[category].zh
                                : categoryLabels[category].en}
                            </button>
                          ),
                        )}
                      </div>
                      <small className="admin-node-batch-hint">
                        {zh
                          ? "可多选。例如 GPU 服务器选择「云算力」，机器人本体选择「端真机」。"
                          : "Multiple selection. For example, choose Cloud for GPU servers and Robot for robot devices."}
                      </small>
                    </>
                  )}
                </div>
                <div
                  className={`admin-node-batch-field${batchFields.has("gpu") ? " active" : ""}`}
                >
                  <button
                    type="button"
                    className="admin-node-batch-field-toggle"
                    aria-pressed={batchFields.has("gpu")}
                    onClick={() => toggleBatchField("gpu")}
                  >
                    <span className="admin-node-batch-field-icon">
                      <CloudCog size={16} />
                    </span>
                    <span>
                      <strong>{zh ? "GPU 型号" : "GPU model"}</strong>
                      <small>
                        {batchMixedFields.has("gpu")
                          ? zh
                            ? "当前存在多个值"
                            : "Multiple current values"
                          : batchGPUModel || (zh ? "当前未设置" : "Not set")}
                      </small>
                    </span>
                    <i>
                      {batchFields.has("gpu")
                        ? zh
                          ? "将修改"
                          : "Changing"
                        : zh
                          ? "保持原值"
                          : "Keep"}
                    </i>
                  </button>
                  <input
                    hidden={!batchFields.has("gpu")}
                    value={batchGPUModel}
                    onChange={(event) => setBatchGPUModel(event.target.value)}
                    placeholder={
                      batchMixedFields.has("gpu")
                        ? zh
                          ? "多个不同值"
                          : "Multiple values"
                        : "NVIDIA H800"
                    }
                  />
                  {batchFields.has("gpu") && (
                    <div className="admin-node-batch-examples">
                      <span>{zh ? "示例" : "Examples"}</span>
                      {["NVIDIA H800", "NVIDIA A100", "NVIDIA RTX 4090"].map(
                        (value) => (
                          <button
                            type="button"
                            key={value}
                            onClick={() => setBatchGPUModel(value)}
                          >
                            {value}
                          </button>
                        ),
                      )}
                    </div>
                  )}
                </div>
                <div
                  className={`admin-node-batch-field${batchFields.has("device") ? " active" : ""}`}
                >
                  <button
                    type="button"
                    className="admin-node-batch-field-toggle"
                    aria-pressed={batchFields.has("device")}
                    onClick={() => toggleBatchField("device")}
                  >
                    <span className="admin-node-batch-field-icon">
                      <Server size={16} />
                    </span>
                    <span>
                      <strong>
                        {zh ? "具身设备型号" : "Embodied device model"}
                      </strong>
                      <small>
                        {batchMixedFields.has("device")
                          ? zh
                            ? "当前存在多个值"
                            : "Multiple current values"
                          : batchDeviceModel || (zh ? "当前未设置" : "Not set")}
                      </small>
                    </span>
                    <i>
                      {batchFields.has("device")
                        ? zh
                          ? "将修改"
                          : "Changing"
                        : zh
                          ? "保持原值"
                          : "Keep"}
                    </i>
                  </button>
                  <input
                    hidden={!batchFields.has("device")}
                    value={batchDeviceModel}
                    onChange={(event) =>
                      setBatchDeviceModel(event.target.value)
                    }
                    placeholder={
                      batchMixedFields.has("device")
                        ? zh
                          ? "多个不同值"
                          : "Multiple values"
                        : "Unitree G1"
                    }
                  />
                  {batchFields.has("device") && (
                    <div className="admin-node-batch-examples">
                      <span>{zh ? "示例" : "Examples"}</span>
                      {["Unitree G1", "Unitree Go2", "Robodog OT-T12"].map(
                        (value) => (
                          <button
                            type="button"
                            key={value}
                            onClick={() => setBatchDeviceModel(value)}
                          >
                            {value}
                          </button>
                        ),
                      )}
                    </div>
                  )}
                </div>
              </fieldset>
            )}
            {batchPreview && (
              <div className="node-batch-preview">
                <h3>{zh ? "确认变更预览" : "Review changes"}</h3>
                <p>
                  {zh
                    ? "未启用字段保持不变；各节点独立保存，不是跨节点事务。"
                    : "Disabled fields remain unchanged. Each node saves independently; this is not a transaction."}
                </p>
                <ul>
                  {batchTargets.map((node) => (
                    <li key={nodeKey(node)}>
                      <strong>{nodeKey(node)}</strong>
                      {batchFields.has("location") && (
                        <p>
                          <span>{zh ? "位置" : "Location"}</span>
                          <span>
                            {managementValue(node, "rlark.io/city") || '""'} →{" "}
                            {batchLocation.trim() || '""'}
                          </span>
                        </p>
                      )}
                      {batchFields.has("region") && (
                        <p>
                          <span>{zh ? "区域" : "Region"}</span>
                          <span>
                            {managementValue(node, "rlark.io/region") || '""'} →{" "}
                            {batchRegion.trim() || '""'}
                          </span>
                        </p>
                      )}
                      {batchFields.has("gpu") && (
                        <p>
                          <span>GPU</span>
                          <span>
                            {getNodeGPUModel(node) || '""'} →{" "}
                            {batchGPUModel.trim() || '""'}
                          </span>
                        </p>
                      )}
                      {batchFields.has("device") && (
                        <p>
                          <span>{zh ? "设备" : "Device"}</span>
                          <span>
                            {getNodeDeviceModel(node) || '""'} →{" "}
                            {batchDeviceModel.trim() || '""'}
                          </span>
                        </p>
                      )}
                      {batchFields.has("categories") && (
                        <p>
                          <span>{zh ? "分类" : "Categories"}</span>
                          <span>
                            {getNodeCategories(node).join(", ")} →{" "}
                            {batchCategories.join(", ") ||
                              (zh ? "明确无分类" : "Explicitly none")}
                          </span>
                        </p>
                      )}
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {batchResults.length > 0 && (
              <div className="node-batch-results-block">
                <h3>{zh ? "逐节点保存结果" : "Per-node results"}</h3>
                <ul
                  className="node-batch-results"
                  aria-label={zh ? "逐节点保存结果" : "Per-node results"}
                >
                  {batchResults.map((result) => (
                    <li
                      key={result.key}
                      className={`node-batch-result ${result.ok ? "is-ok" : "is-failed"}`}
                    >
                      <strong>{result.key}</strong>
                      <span className="node-batch-result-state">
                        {result.ok
                          ? zh
                            ? "成功"
                            : "Succeeded"
                          : zh
                            ? "失败"
                            : "Failed"}
                      </span>
                      <span className="node-batch-result-message">
                        {result.message}
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {error && !batchResults.length && (
              <p className="cert-error" role="alert">
                {error}
              </p>
            )}
          </section>
        </NodeEditorDialog>
      )}

      {loading ? (
        <p className="muted">{zh ? "加载中..." : "Loading..."}</p>
      ) : (
        <NodeResourceBrowser
          nodes={nodes}
          copy={c}
          onRefresh={handleRefresh}
          refreshing={refreshing}
          onSelectNode={(name, namespace) =>
            onNavigate(`${namespace ?? ""}/${name}`)
          }
          nodeWorkloads={nodeWorkloads}
          onToggleScheduling={toggleCordon}
          updatingNode={cordoningNode ?? removingNode ?? drainingNode}
          onUnmanageNode={unmanageNode}
          onDrainNode={drainNode}
          onUndrainNode={undrainNode}
          selectedNodeKeys={selectedNodeKeys}
          onSelectionChange={setSelectedNodeKeys}
          onSelectFiltered={(keys) =>
            setSelectedNodeKeys((current) => new Set([...current, ...keys]))
          }
          onClearSelection={() => setSelectedNodeKeys(new Set())}
        />
      )}
      {confirmDialog}
    </div>
  );
}
import { nodesApi, podsApi, tasksApi } from "../backend";
