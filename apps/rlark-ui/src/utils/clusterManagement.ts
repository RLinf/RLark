import type { ClusterDataPlaneNodes } from "../backend";
import type { ClusterSummary } from "../types";

export function isValidAgentID(id: string): boolean {
  return (
    /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(id) &&
    id.length <= 57 &&
    id.trim() === id
  );
}

// Legacy missing values retain unified Kubernetes management, never inferred
// from Node runtimes or an absent Cluster Agent heartbeat.
export function isNodeOnlyCluster(cluster: ClusterSummary): boolean {
  return cluster.managementMode === "NodeOnly";
}

export function supportsServiceAccess(cluster: ClusterSummary): boolean {
  return !cluster.managementMode || cluster.managementMode === "ClusterAgent";
}

export function clusterManagementLabel(
  cluster: ClusterSummary,
  zh: boolean,
): string {
  return isNodeOnlyCluster(cluster)
    ? zh
      ? "主机逐台接入"
      : "Per-host access"
    : zh
      ? "集群统一接入"
      : "Cluster-wide access";
}

export function clusterAccessLabel(
  cluster: ClusterSummary,
  zh: boolean,
): string {
  if (cluster.accessReason === "NoNodesRegistered")
    return zh ? "暂无节点" : "No nodes";
  if (cluster.accessStatus === "True")
    return zh ? "接入正常" : "Access healthy";
  if (cluster.accessReason === "NodeServicesDegraded")
    return zh ? "接入降级" : "Access degraded";
  if (cluster.accessStatus === "False")
    return zh ? "接入异常" : "Access unavailable";
  return zh ? "接入状态未知" : "Access unknown";
}

// The two standard reasons are already represented by the main access label;
// only surface an extra reason when it adds diagnostic information.
export function clusterAccessReasonDetail(
  cluster: ClusterSummary,
  zh: boolean,
): string {
  if (
    cluster.accessStatus === "True" ||
    !cluster.accessReason ||
    cluster.accessReason === "NoNodesRegistered" ||
    cluster.accessReason === "NodeServicesDegraded"
  )
    return "";
  return zh
    ? `原因：${cluster.accessReason}`
    : `Reason: ${cluster.accessReason}`;
}

// Empty node lists omit "nodes" on the wire. Only a successful inventory
// distinguishes an empty cluster from an unavailable cluster Agent.
export function nodeInventorySummary(
  data: ClusterDataPlaneNodes | null,
  zh: boolean,
): string {
  if (!data || data.error)
    return zh
      ? "暂时无法获取节点，请检查集群 Agent 连接和权限后重试。"
      : "Node list unavailable. Check the cluster Agent connection and permissions, then retry.";
  const nodes = data.nodes ?? [];
  const unmanaged = nodes.filter((node) => !node.managed).length;
  return zh
    ? `${unmanaged} 未纳管 · ${nodes.length - unmanaged} 已纳管`
    : `${unmanaged} unmanaged · ${nodes.length - unmanaged} managed`;
}
