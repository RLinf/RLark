import type { ClusterSummary } from "../types.js";
import type { NodeServiceCertificateRequest } from "../backend.js";

export function validClusterID(id: string): boolean {
  return id.length <= 57 && /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(id);
}

// ClusterInfo.id is the Cluster CR name used for cluster routes. Signing and
// stored Agent material use the logical client_id. Prefer the explicit field;
// the only fallback is a controlled parse of the canonical agent namespace so
// older Gateways still work without guessing from metadata.name.
export function resolveClusterClientID(
  cluster: ClusterSummary,
): string | undefined {
  if (!cluster.agentNamespace || cluster.agentNamespaceConflict)
    return undefined;
  if (cluster.clientId !== undefined)
    return validClusterID(cluster.clientId) &&
      cluster.agentNamespace === `rlark-${cluster.clientId}`
      ? cluster.clientId
      : undefined;
  const prefix = "rlark-";
  if (!cluster.agentNamespace.startsWith(prefix)) return undefined;
  const candidate = cluster.agentNamespace.slice(prefix.length);
  return validClusterID(candidate) ? candidate : undefined;
}

export function nodeServiceRequest(
  cluster: ClusterSummary,
  nodeID: string,
  runtime: "Docker" | "Raw",
): NodeServiceCertificateRequest {
  const clientID = resolveClusterClientID(cluster);
  if (
    cluster.managementMode !== "NodeOnly" ||
    !cluster.uid ||
    !cluster.tenantId ||
    cluster.agentNamespaceConflict ||
    !clientID
  ) {
    throw new Error(
      "Refresh the cluster: an unambiguous NodeOnly identity, UID and tenant are required.",
    );
  }
  if (
    !validClusterID(clientID) ||
    !nodeID ||
    nodeID !== nodeID.trim() ||
    nodeID.length > 253
  ) {
    throw new Error("Invalid cluster or stable Node ID.");
  }
  return {
    cluster_id: clientID,
    cluster_uid: cluster.uid,
    tenant_id: cluster.tenantId,
    node_id: nodeID,
    runtime,
  };
}
