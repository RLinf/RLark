import type { CRDNode, NodeCategory } from "../types.js";

export const NODE_CATEGORY_LABEL = "rlark.io/node-category";
export const NODE_CATEGORY_PREFIX = "rlark.io/node-category-";

const categoryOrder = ["cloud", "edge", "robot"] as const;
const descriptionKeys = new Set([
  "rlark.io/city",
  "rlark.io/region",
  "rlark.io/gpu-model",
  "rlark.io/device-model",
  "rlark.io/model",
  NODE_CATEGORY_LABEL,
  `${NODE_CATEGORY_PREFIX}cloud`,
  `${NODE_CATEGORY_PREFIX}edge`,
  `${NODE_CATEGORY_PREFIX}robot`,
]);

export function metadataStateLabel(state: string, zh: boolean) {
  const labels: Record<string, string> = {
    Pending: "等待应用",
    Applied: "已应用",
    Conflict: "归属冲突",
    Failed: "应用失败",
  };
  return zh ? (labels[state] ?? state) : state;
}

export const managementFields = [
  { key: "rlark.io/city", zh: "物理位置", en: "Location" },
  { key: "rlark.io/region", zh: "区域", en: "Region" },
  { key: "rlark.io/gpu-model", zh: "GPU 型号", en: "GPU model" },
  { key: "rlark.io/device-model", zh: "设备型号", en: "Device model" },
] as const;
export const categoryFields = categoryOrder;

export interface DescriptionValue {
  value: string;
  exists: boolean;
}

export function isDescriptionKey(key: string): boolean {
  return descriptionKeys.has(key);
}

function descriptionFrom(
  node: CRDNode,
  key: string,
  includeAnnotations: boolean,
): DescriptionValue {
  if (!isDescriptionKey(key)) return { value: "", exists: false };
  const sources: Array<Record<string, string> | undefined> = [
    ...(includeAnnotations ? [node.metadata?.annotations] : []),
    node.metadata?.labels,
    node.status?.observedNodeLabels,
  ];
  for (const source of sources) {
    if (source && Object.hasOwn(source, key)) {
      return { value: source[key] ?? "", exists: true };
    }
  }
  if (key === "rlark.io/gpu-model" || key === "rlark.io/device-model") {
    return descriptionFrom(node, "rlark.io/model", includeAnnotations);
  }
  return { value: "", exists: false };
}

// Mirrors nodemetadata.Description: presence (including an empty value) stops
// fallback; only registered management keys gain description semantics.
export function descriptionValue(node: CRDNode, key: string): DescriptionValue {
  return descriptionFrom(node, key, true);
}

export function managementValue(node: CRDNode, key: string): string {
  return descriptionValue(node, key).value;
}

export function managementOverridePresent(node: CRDNode, key: string) {
  return Boolean(
    node.metadata?.annotations && Object.hasOwn(node.metadata.annotations, key),
  );
}

export function managementValueWithoutOverride(node: CRDNode, key: string) {
  return descriptionFrom(node, key, false).value;
}

export interface NodeCategoryResolution {
  categories: NodeCategory[];
  error?: string;
}

function parseCategorySource(
  source: Record<string, string>,
  legacy: boolean,
): NodeCategoryResolution {
  const selected = new Set<(typeof categoryOrder)[number]>();
  if (
    legacy &&
    Object.hasOwn(source, NODE_CATEGORY_LABEL) &&
    source[NODE_CATEGORY_LABEL] !== ""
  ) {
    for (const value of (source[NODE_CATEGORY_LABEL] ?? "").split(",")) {
      const category = value.trim();
      if (!categoryOrder.includes(category as (typeof categoryOrder)[number])) {
        return {
          categories: [],
          error: `invalid node category in ${NODE_CATEGORY_LABEL}`,
        };
      }
      selected.add(category as (typeof categoryOrder)[number]);
    }
  }
  for (const category of categoryOrder) {
    const key = `${NODE_CATEGORY_PREFIX}${category}`;
    if (!Object.hasOwn(source, key)) continue;
    const value = source[key];
    if (value !== "true" && value !== "false") {
      return {
        categories: [],
        error: `classification "${key}" must be true or false`,
      };
    }
    if (value === "true") selected.add(category);
  }
  return {
    categories: categoryOrder.filter((category) => selected.has(category)),
  };
}

// Mirrors nodemetadata.Categories: canonical booleans are one complete source;
// legacy forms come from the first map with category keys and never union
// across maps. Malformed values surface as errors instead of inferred values.
export function resolveNodeCategories(node: CRDNode): NodeCategoryResolution {
  const annotations = node.metadata?.annotations;
  if (annotations) {
    for (const category of categoryOrder) {
      if (Object.hasOwn(annotations, `${NODE_CATEGORY_PREFIX}${category}`))
        return parseCategorySource(annotations, false);
    }
  }
  for (const source of [
    node.metadata?.annotations,
    node.metadata?.labels,
    node.status?.observedNodeLabels,
  ]) {
    if (!source) continue;
    if (Object.hasOwn(source, NODE_CATEGORY_LABEL))
      return parseCategorySource(source, true);
    for (const category of categoryOrder) {
      if (Object.hasOwn(source, `${NODE_CATEGORY_PREFIX}${category}`))
        return parseCategorySource(source, true);
    }
  }
  return { categories: [] };
}

export function getNodeCategories(node: CRDNode): NodeCategory[] {
  const resolved = resolveNodeCategories(node);
  if (resolved.error || resolved.categories.length === 0) return ["unknown"];
  return resolved.categories;
}

export function reservedMetadataKey(key: string): boolean {
  const domain = key.includes("/") ? key.split("/")[0] : "";
  return (
    key === "skip-sync" ||
    ["rlark.io", "kubernetes.io", "k8s.io"].some(
      (value) => domain === value || domain.endsWith(`.${value}`),
    )
  );
}

export function managementPatch(
  node: CRDNode,
  draft: Record<string, string>,
  changed: Set<string>,
  removed: Set<string> = new Set(),
): Record<string, string | null> {
  // Only explicitly changed fields. Empty values suppress legacy fallback;
  // null removes the management override and restores compatibility reads.
  const patch: Record<string, string | null> = {};
  for (const key of new Set([...changed, ...removed])) {
    if (removed.has(key)) {
      if (managementOverridePresent(node, key)) patch[key] = null;
      continue;
    }
    const desired = draft[key] ?? "";
    if (node.metadata?.annotations?.[key] !== desired) patch[key] = desired;
  }
  return patch;
}

export function assertSameNode(expected: CRDNode, current: CRDNode): void {
  if (
    !expected.metadata.uid ||
    expected.metadata.uid !== current.metadata.uid ||
    expected.metadata.name !== current.metadata.name ||
    expected.metadata.namespace !== current.metadata.namespace
  ) {
    throw new Error(
      "Node instance changed or UID is missing; refresh before editing.",
    );
  }
}

export function sameStringMap(
  left: Record<string, string> = {},
  right: Record<string, string> = {},
): boolean {
  const keys = Object.keys(left);
  return (
    keys.length === Object.keys(right).length &&
    keys.every((key) => left[key] === right[key])
  );
}

// Canonical JSON matching Go encoding/json for a map[string]string: sorted
// keys, no insignificant whitespace, HTML characters and U+2028/U+2029 escaped.
function goJSONString(value: string): string {
  return JSON.stringify(value).replace(
    /[<>&\u2028\u2029]/g,
    (character) =>
      `\\u${character.charCodeAt(0).toString(16).padStart(4, "0")}`,
  );
}

export function canonicalMetadataJSON(
  values: Record<string, string> | undefined,
): string {
  const map = values ?? {};
  return `{${Object.keys(map)
    .sort()
    .map((key) => `${goJSONString(key)}:${goJSONString(map[key] ?? "")}`)
    .join(",")}}`;
}

const sha256Constants = [
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1,
  0x923f82a4, 0xab1c5ed5, 0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3,
  0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174, 0xe49b69c1, 0xefbe4786,
  0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147,
  0x06ca6351, 0x14292967, 0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13,
  0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85, 0xa2bfe8a1, 0xa81a664b,
  0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a,
  0x5b9cca4f, 0x682e6ff3, 0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208,
  0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
];

function sha256Hex(text: string): string {
  const bytes = new TextEncoder().encode(text);
  const bitLength = bytes.length * 8;
  const paddedLength = Math.ceil((bytes.length + 9) / 64) * 64;
  const data = new Uint8Array(paddedLength);
  data.set(bytes);
  data[bytes.length] = 0x80;
  const view = new DataView(data.buffer);
  view.setUint32(paddedLength - 8, Math.floor(bitLength / 0x100000000));
  view.setUint32(paddedLength - 4, bitLength >>> 0);

  const hash = [
    0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c,
    0x1f83d9ab, 0x5be0cd19,
  ];
  const words = new Uint32Array(64);
  const rotate = (value: number, count: number) =>
    (value >>> count) | (value << (32 - count));
  for (let offset = 0; offset < paddedLength; offset += 64) {
    for (let index = 0; index < 16; index++)
      words[index] = view.getUint32(offset + index * 4);
    for (let index = 16; index < 64; index++) {
      const s0 =
        rotate(words[index - 15], 7) ^
        rotate(words[index - 15], 18) ^
        (words[index - 15] >>> 3);
      const s1 =
        rotate(words[index - 2], 17) ^
        rotate(words[index - 2], 19) ^
        (words[index - 2] >>> 10);
      words[index] = (words[index - 16] + s0 + words[index - 7] + s1) >>> 0;
    }
    let [a, b, c, d, e, f, g, h] = hash;
    for (let index = 0; index < 64; index++) {
      const s1 = rotate(e, 6) ^ rotate(e, 11) ^ rotate(e, 25);
      const choice = (e & f) ^ (~e & g);
      const temp1 =
        (h + s1 + choice + sha256Constants[index] + words[index]) >>> 0;
      const s0 = rotate(a, 2) ^ rotate(a, 13) ^ rotate(a, 22);
      const majority = (a & b) ^ (a & c) ^ (b & c);
      const temp2 = (s0 + majority) >>> 0;
      h = g;
      g = f;
      f = e;
      e = (d + temp1) >>> 0;
      d = c;
      c = b;
      b = a;
      a = (temp1 + temp2) >>> 0;
    }
    hash[0] = (hash[0] + a) >>> 0;
    hash[1] = (hash[1] + b) >>> 0;
    hash[2] = (hash[2] + c) >>> 0;
    hash[3] = (hash[3] + d) >>> 0;
    hash[4] = (hash[4] + e) >>> 0;
    hash[5] = (hash[5] + f) >>> 0;
    hash[6] = (hash[6] + g) >>> 0;
    hash[7] = (hash[7] + h) >>> 0;
  }
  return hash.map((value) => value.toString(16).padStart(8, "0")).join("");
}

export function nodeLabelsRevision(labels: Record<string, string> | undefined) {
  return sha256Hex(canonicalMetadataJSON(labels));
}

export function nodeAnnotationsRevision(
  annotations: Record<string, string> | undefined,
) {
  return nodeLabelsRevision(annotations);
}

export type MetadataKind = "labels" | "annotations";
export interface MetadataFeedback {
  observedGeneration?: number;
  desiredRevision?: string;
  appliedRevision?: string;
  state: string;
  reason?: string;
  message?: string;
  observedAt?: string;
}

export type FeedbackReason =
  | "current"
  | "missing-feedback"
  | "missing-observed-at"
  | "stale-generation"
  | "stale-desired"
  | "stale-applied";

export interface MetadataFeedbackStatus {
  current: boolean;
  reason: FeedbackReason;
  desiredRevision: string;
}

export function metadataFeedbackDesiredRevision(
  node: CRDNode,
  kind: MetadataKind,
) {
  return kind === "labels"
    ? nodeLabelsRevision(node.spec?.nodeLabels)
    : nodeAnnotationsRevision(node.spec?.nodeAnnotations);
}

export function metadataFeedbackStatus(
  node: CRDNode,
  kind: MetadataKind,
  feedback: MetadataFeedback | undefined,
): MetadataFeedbackStatus {
  const desiredRevision = metadataFeedbackDesiredRevision(node, kind);
  if (!feedback)
    return { current: false, reason: "missing-feedback", desiredRevision };
  if (
    node.metadata.generation === undefined ||
    feedback.observedGeneration === undefined ||
    feedback.observedGeneration !== node.metadata.generation
  )
    return { current: false, reason: "stale-generation", desiredRevision };
  if (!feedback.desiredRevision || feedback.desiredRevision !== desiredRevision)
    return { current: false, reason: "stale-desired", desiredRevision };
  const observedAt = feedback.observedAt
    ? Date.parse(feedback.observedAt)
    : Number.NaN;
  if (!Number.isFinite(observedAt) || observedAt <= 0)
    return { current: false, reason: "missing-observed-at", desiredRevision };
  if (
    feedback.state === "Applied" &&
    (!feedback.appliedRevision || feedback.appliedRevision !== desiredRevision)
  )
    return { current: false, reason: "stale-applied", desiredRevision };
  return { current: true, reason: "current", desiredRevision };
}

export function feedbackReasonLabel(reason: FeedbackReason, zh: boolean) {
  const labels: Record<FeedbackReason, { zh: string; en: string }> = {
    current: { zh: "对应当前期望", en: "matches current intent" },
    "missing-feedback": { zh: "尚未收到反馈", en: "no feedback reported" },
    "missing-observed-at": {
      zh: "反馈缺少有效观察时间",
      en: "feedback has no valid observation time",
    },
    "stale-generation": {
      zh: "反馈未对应当前 generation",
      en: "feedback is for an older generation",
    },
    "stale-desired": {
      zh: "反馈未对应当前期望 revision",
      en: "feedback is for another desired revision",
    },
    "stale-applied": {
      zh: "Applied 缺少匹配的 appliedRevision",
      en: "Applied lacks a matching appliedRevision",
    },
  };
  return zh ? labels[reason].zh : labels[reason].en;
}

export { categoryOrder };
