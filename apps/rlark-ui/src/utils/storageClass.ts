import type { StorageClass } from "../data";

export type StorageClassRecord = Partial<StorageClass> & {
  storageClassName?: string;
  access_key_id?: string;
  path_style?: boolean;
  created_at?: string;
};

/** Gateway returns the stable declaration ID in storageClassName. */
export function normalizeStorageClass(raw: StorageClassRecord): StorageClass {
  const id = raw.storageClassName || raw.id || raw.name || "";
  return {
    id,
    name: raw.name || id,
    namespace: raw.namespace ?? "default",
    clusters: Array.isArray(raw.clusters) ? raw.clusters : [],
    provider: raw.provider ?? "",
    endpoint: raw.endpoint ?? "",
    region: raw.region ?? "",
    bucket: raw.bucket ?? "",
    accessKeyId: raw.accessKeyId ?? raw.access_key_id ?? "",
    pathStyle: Boolean(raw.pathStyle ?? raw.path_style),
    description: raw.description ?? "",
    createdAt: raw.createdAt ?? raw.created_at ?? "",
  };
}

/** Keep old detail links usable only when their display name is unambiguous. */
export function resolveStorageClass(classes: StorageClass[], ref?: string) {
  if (!ref) return undefined;
  const byID = classes.filter((item) => item.id === ref);
  if (byID.length) return byID.length === 1 ? byID[0] : undefined;
  const byName = classes.filter((item) => item.name === ref);
  return byName.length === 1 ? byName[0] : undefined;
}
