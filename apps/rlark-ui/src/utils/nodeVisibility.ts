import type { CRDNode, NodeCategory } from "../types";
import {
  getNodeCategories,
  NODE_CATEGORY_LABEL,
  resolveNodeCategories,
} from "./nodeMetadata.js";

export { NODE_CATEGORY_LABEL, resolveNodeCategories };

// RLark-managed Node marker. The data-plane Agent copies this label from the
// local Kubernetes Node onto the management Node CR, so its presence is the
// authoritative signal that a node belongs to the RLark fleet. Visibility keys
// off this marker rather than the Kubernetes role: an operator may manage a
// control-plane node, and the Gateway data-plane view marks it managed too.
export const NODE_ENABLED_LABEL = "rlark.io/enabled";

// getNodeAllLabels returns the labels the data-plane Agent observed on the local
// Kubernetes Node (status.observedNodeLabels). This is the only source for label
// display and editing: metadata.labels on the management CR only receives RLark
// system labels written by the Agent, so it is never used as a fallback except
// for registered legacy management descriptions.
export function getNodeAllLabels(node: CRDNode): Record<string, string> {
  return node.status?.observedNodeLabels ?? {};
}

export function getNodeCategory(node: CRDNode): NodeCategory {
  return getNodeCategories(node)[0] ?? "unknown";
}

export { getNodeCategories };

export function hasNodeCategory(node: CRDNode, category: NodeCategory) {
  const resolved = resolveNodeCategories(node);
  return !resolved.error && resolved.categories.includes(category);
}

// Reports whether a Node belongs to the RLark fleet and therefore appears in
// the Worker view. RLark-managed nodes are marked with NODE_ENABLED_LABEL;
// category labels only group Workers, and the Kubernetes role does not gate
// visibility.
export function isBusinessWorkerNode(node: CRDNode): boolean {
  // This only controls presentation; Gateway enforces authorized Cluster scope.
  // Non-Kubernetes registration must not forge Kubernetes membership labels.
  if (
    (node.spec?.runtime?.type === "Docker" ||
      node.spec?.runtime?.type === "Raw") &&
    node.spec?.identity?.id
  )
    return true;
  const labels = getNodeAllLabels(node);
  return labels[NODE_ENABLED_LABEL] === "true";
}
