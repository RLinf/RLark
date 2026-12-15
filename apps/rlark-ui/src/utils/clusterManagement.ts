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

export function clusterManagementLabel(
  cluster: ClusterSummary,
  zh: boolean,
): string {
  return isNodeOnlyCluster(cluster)
    ? zh
      ? "分散节点"
      : "Independent nodes"
    : zh
      ? "统一管理"
      : "Cluster Agent";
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
