import {
  AUTH_TOKEN_KEY,
  PASSWORD_CHANGE_KEY,
  TENANT_HEADER,
  readCurrentTenant,
  request,
  requestJson,
  withQuery,
  type LoginResponse,
} from "./api.js";
import type {
  AgentCertListItem,
  CRDDomain,
  CRDNode,
  CRDPod,
  ClusterSummary,
  SignAgentCertResponse,
} from "./types.js";
import type { Job } from "./data.js";
import type { StorageClassRecord } from "./utils/storageClass.js";
import type { CRDJob, CRDTask } from "./crdModels.js";
import type {
  CurrentUser,
  UsageBinding,
  TenantEvent,
  TenantMember,
  TenantOverview,
  TenantSummary,
} from "./utils/tenant.js";

type ItemList<T> = { items?: T[] };
type DataResponse<T> = { data?: T };
const crdRoot = "/api/v1/rlinf.io/v1alpha1";
const resourcePath = (resource: string, name?: string) =>
  `${crdRoot}/${resource}${name ? `/${encodeURIComponent(name)}` : ""}`;

export interface SystemConfigResponse {
  ssh?: { jumpHost?: string; jumpPort?: string };
  sshJumpHost?: string;
  sshJumpPort?: string;
  log?: {
    backend?: string;
    config?: {
      endpoint?: string;
      project?: string;
      logstore?: string;
      accessKeyId?: string;
      accessKeySecret?: string;
    };
  };
  deployment?: DeploymentConfig;
}

export interface DeploymentConfig {
  apiVersion?: string;
  kind?: string;
  plane?: "data";
  controlPlaneAddress?: string;
  sshAddress?: string;
  insecureSkipTlsVerify?: boolean;
  kubernetes?: {
    kubeconfig?: string;
    agentImage?: string;
    image?: string;
    imagePullPolicy?: "" | "Always" | "IfNotPresent" | "Never";
    imagePullSecrets?: string[];
    containerdSocket?: string;
  };
}

let systemConfigCache: SystemConfigResponse | undefined;
let systemConfigRequest: Promise<SystemConfigResponse> | undefined;

export interface SSHKeyItem {
  id: string;
  name: string;
  ownerId?: string;
  user: string;
  public_key: string;
  added_at: string;
}

export interface ImageRegistryItem {
  tenantID?: string;
  createdBy?: string;
  createdByUsername?: string;
  createdAt?: string;
  id: string;
  name: string;
  registry: string;
  username: string;
  clusterSelection: {
    mode: "None" | "Selected" | "All";
    clusters: string[];
  };
}

export interface LocalizedText {
  zh: string;
  en: string;
}

export interface ApiReferenceEndpoint {
  method: string;
  path: string;
  description: LocalizedText;
  example: unknown;
}

export interface ApiReferenceSection {
  id: string;
  title: LocalizedText;
  description: LocalizedText;
  endpoints: ApiReferenceEndpoint[] | null;
}

export interface ApiReferenceResponse {
  title: LocalizedText;
  description: LocalizedText;
  sections: ApiReferenceSection[];
}

export const authApi = {
  login(username: string, password: string) {
    return requestJson<LoginResponse>("/api/v1/auth/login", {
      method: "POST",
      body: { username, password },
    });
  },
};

export const apiReferenceApi = {
  get() {
    return requestJson<ApiReferenceResponse>("/api/v1/api-reference");
  },
};

export type AccessProfile = {
  clusterID: string;
  clusterUID: string;
  profileID?: string;
  revision: number;
  mode: "relay" | "direct";
  configured: boolean;
};
export type AccessAction =
  "test" | "direct" | "relay" | "delete" | "credential";
export const clusterAccessApi = {
  async get(id: string, signal?: AbortSignal) {
    const result = await requestJson<DataResponse<AccessProfile>>(
      `/api/v1/clusters/${encodeURIComponent(id)}/access`,
      { signal },
    );
    if (!result.data) throw new Error("Missing profile");
    return result.data;
  },
  async apply(p: AccessProfile, action: AccessAction, content?: string) {
    const base = `/api/v1/clusters/${encodeURIComponent(p.clusterID)}/access`;
    const expected = {
      expectedClusterUID: p.clusterUID,
      expectedProfileID: p.profileID ?? null,
      expectedRevision: p.revision,
    };
    if (action === "delete") {
      const params = new URLSearchParams({
        ...expected,
        expectedProfileID: p.profileID ?? "",
        expectedRevision: String(p.revision),
      });
      return request(`${base}?${params}`, { method: "DELETE" });
    }
    if (action === "test")
      return requestJson(`${base}/test`, { method: "POST", body: expected });
    if (action === "credential")
      return requestJson(`${base}/credential`, {
        method: "PUT",
        body: {
          ...expected,
          provider: "kubernetes",
          credential: { type: "kubeconfig", content },
        },
      });
    return requestJson(`${base}/mode`, {
      method: "PUT",
      body: { ...expected, mode: action },
    });
  },
};

export const clustersApi = {
  async create(clusterID: string, managementMode: "ClusterAgent" | "NodeOnly") {
    const response = await requestJson<DataResponse<ClusterSummary>>(
      "/api/v1/clusters",
      {
        method: "POST",
        body: {
          cluster_id: clusterID,
          tenant_id: "default",
          management_mode: managementMode,
        },
      },
    );
    if (!response.data?.uid)
      throw new Error(
        "Cluster creation result is unconfirmed; refresh the cluster list before retrying.",
      );
    return response.data;
  },
  async createNodeService(clusterID: string) {
    // The console's creation scope is explicitly default, not a namespace-derived tenant.
    const response = await requestJson<DataResponse<ClusterSummary>>(
      "/api/v1/clusters/node-service",
      { method: "POST", body: { cluster_id: clusterID, tenant_id: "default" } },
    );
    if (!response.data?.uid)
      throw new Error(
        "Cluster creation result is unconfirmed; refresh the cluster list before retrying.",
      );
    return response.data;
  },
  async list<T = unknown>(tenantID?: string, signal?: AbortSignal) {
    const response = await requestJson<DataResponse<T[]>>("/api/v1/clusters", {
      headers: tenantID ? { [TENANT_HEADER]: tenantID } : undefined,
      signal,
    });
    return response.data ?? [];
  },
  async get<T = unknown>(id: string) {
    const response = await requestJson<DataResponse<T>>(
      `/api/v1/clusters/${encodeURIComponent(id)}`,
    );
    return response.data;
  },
  lifecycle(
    id: string,
    action: "cordon" | "uncordon" | "drain" | "undrain" | "delist" | "restore",
  ) {
    return requestJson<DataResponse<unknown>>(
      `/api/v1/clusters/${encodeURIComponent(id)}/${action}`,
      { method: "POST" },
    );
  },
  remove(id: string) {
    return requestJson<DataResponse<unknown>>(
      `/api/v1/clusters/${encodeURIComponent(id)}/delete`,
      { method: "POST" },
    );
  },
};

function resourceApi<T>(resource: string) {
  return {
    async list(
      query: Record<string, string | undefined> = {},
      signal?: AbortSignal,
    ) {
      const response = await requestJson<ItemList<T>>(
        withQuery(resourcePath(resource), query),
        { signal },
      );
      return response.items ?? [];
    },
    get(name: string, query: Record<string, string | undefined> = {}) {
      return requestJson<T>(withQuery(resourcePath(resource, name), query));
    },
    create(body: object, headers?: HeadersInit) {
      return requestJson<T>(resourcePath(resource), {
        method: "POST",
        headers,
        body,
      });
    },
    replace(
      name: string,
      body: object,
      namespace?: string,
      headers?: HeadersInit,
    ) {
      return requestJson<T>(
        withQuery(resourcePath(resource, name), { namespace }),
        { method: "PUT", headers, body },
      );
    },
    patch(name: string, body: object, namespace?: string) {
      return requestJson<T>(
        withQuery(resourcePath(resource, name), { namespace }),
        { method: "PATCH", body },
      );
    },
    remove(name: string, namespace?: string) {
      return request(withQuery(resourcePath(resource, name), { namespace }), {
        method: "DELETE",
      });
    },
  };
}

export const nodesApi = {
  ...resourceApi<CRDNode>("nodes"),
  patchAnnotations(
    name: string,
    annotations: Record<string, string | null>,
    namespace?: string,
  ) {
    return requestJson<{ success: boolean; data?: CRDNode }>(
      withQuery(resourcePath("nodes", name) + "/patch-annotations", {
        namespace,
      }),
      { method: "PATCH", body: { annotations } },
    );
  },
  // POST /api/v1/rlinf.io/v1alpha1/nodes/:name/drain?namespace=xxx
  drain(name: string, namespace?: string) {
    return requestJson<{
      success: boolean;
      data?: CRDNode;
      operationId?: string;
    }>(withQuery(resourcePath("nodes", name) + "/drain", { namespace }), {
      method: "POST",
    });
  },
  // POST /api/v1/rlinf.io/v1alpha1/nodes/:name/undrain?namespace=xxx
  undrain(name: string, namespace?: string) {
    return requestJson<{ success: boolean; data?: CRDNode }>(
      withQuery(resourcePath("nodes", name) + "/undrain", { namespace }),
      { method: "POST" },
    );
  },
  // POST /api/v1/rlinf.io/v1alpha1/nodes/:name/uncordon?namespace=xxx
  uncordon(name: string, namespace?: string) {
    return requestJson<{ success: boolean; data?: CRDNode }>(
      withQuery(resourcePath("nodes", name) + "/uncordon", { namespace }),
      { method: "POST" },
    );
  },
  // PATCH /api/v1/rlinf.io/v1alpha1/nodes/:name/patch-labels?namespace=xxx
  // Patches non-system labels on the data-plane Kubernetes Node directly.
  // body is a strategic merge patch of metadata.labels, with null values
  // as delete markers. Gateway resolves the management Node's cluster →
  // agentID and relays the patch through the Server proxy.
  patchLabels(
    name: string,
    labelsPatch: Record<string, string | null>,
    namespace?: string,
  ) {
    return requestJson<{ success: boolean; data?: CRDNode }>(
      withQuery(resourcePath("nodes", name) + "/patch-labels", { namespace }),
      { method: "PATCH", body: { labels: labelsPatch } },
    );
  },
};
export const tasksApi = resourceApi<CRDTask>("tasks");
export const podsApi = {
  ...resourceApi<CRDPod>("pods"),
  events<T = unknown>(name: string) {
    return requestJson<T>(`${resourcePath("pods", name)}/events`);
  },
};
export const domainsApi = resourceApi<CRDDomain>("domains");

export type JobEditTarget = Pick<Job, "name" | "uid" | "resourceVersion">;

export const jobsApi = {
  ...resourceApi<CRDJob>("jobs"),
  async refreshEditTarget(
    source: JobEditTarget,
  ): Promise<JobEditTarget | null> {
    const { metadata } = await jobsApi.get(source.name);
    const { name, uid, resourceVersion, deletionTimestamp } = metadata ?? {};
    if (
      name !== source.name ||
      typeof uid !== "string" ||
      !uid.trim() ||
      typeof resourceVersion !== "string" ||
      !resourceVersion.trim()
    ) {
      throw new Error("无法确认任务实例 / Could not verify the Job identity");
    }
    // Archive reads may still return the exact snapshot the form opened with.
    if (uid === source.uid && resourceVersion === source.resourceVersion)
      return null;
    if (deletionTimestamp) {
      throw new Error(
        "该版本已标记删除，无法绑定 / Cannot bind to a Job marked for deletion",
      );
    }
    return { name, uid, resourceVersion };
  },
  async replaceEdited(
    source: JobEditTarget,
    body: CRDJob,
    headers?: HeadersInit,
  ) {
    const { name, uid, resourceVersion } = source;
    if (!uid || !resourceVersion) {
      throw new Error("请刷新任务后重新编辑 / Refresh the Job before editing");
    }
    return requestJson<CRDJob>(
      withQuery(resourcePath("jobs", name), { mergeMetadata: true }),
      {
        method: "PUT",
        headers,
        body: {
          ...body,
          metadata: {
            name,
            uid,
            resourceVersion,
            labels: body.metadata?.labels,
            annotations: body.metadata?.annotations,
          },
        },
      },
    );
  },
  async listTags<T = { key: string; values: string[] }>(signal?: AbortSignal) {
    const response = await requestJson<ItemList<T>>(
      `${resourcePath("jobs")}/tags`,
      { signal },
    );
    return response.items ?? [];
  },
  setStopped(name: string, stopped: boolean) {
    // 停止：PATCH spec.suspended=true
    // 启动：POST /start（统一接口，活跃或归档都走这里）
    if (stopped) {
      return request(resourcePath("jobs", name), {
        method: "PATCH",
        body: { spec: { suspended: true } },
      });
    }
    return request(`${resourcePath("jobs", name)}/start`, { method: "POST" });
  },
  logs<T>(name: string, query: Record<string, string | undefined>) {
    return requestJson<T>(
      withQuery(`${resourcePath("jobs", name)}/logs`, query),
    );
  },
  logLabelValues<T>(name: string, query: Record<string, string | undefined>) {
    return requestJson<T>(
      withQuery(`${resourcePath("jobs", name)}/logs/label-values`, query),
    );
  },
};

export const systemConfigApi = {
  get(options: { refresh?: boolean } = {}) {
    if (!options.refresh && systemConfigCache) {
      return Promise.resolve(systemConfigCache);
    }
    if (!options.refresh && systemConfigRequest) return systemConfigRequest;

    const pending = requestJson<SystemConfigResponse>("/api/v1/system-config")
      .then((config) => {
        systemConfigCache = config;
        return config;
      })
      .finally(() => {
        if (systemConfigRequest === pending) systemConfigRequest = undefined;
      });
    systemConfigRequest = pending;
    return pending;
  },
  async update(body: object) {
    const config = await requestJson<SystemConfigResponse>(
      "/api/v1/system-config",
      { method: "PUT", body },
    );
    systemConfigCache = config;
    return config;
  },
};

export const tenantsApi = {
  list(q?: string, signal?: AbortSignal) {
    return requestJson<ItemList<TenantSummary>>(
      withQuery("/api/v1/tenants", { q }),
      { signal },
    );
  },
  get(id: string, signal?: AbortSignal) {
    return requestJson<TenantSummary>(
      `/api/v1/tenants/${encodeURIComponent(id)}`,
      { signal },
    );
  },
  create(
    displayName: string,
    ownerUsername: string,
    description?: string,
    initialPassword?: string,
  ) {
    return requestJson<TenantSummary>("/api/v1/tenants", {
      method: "POST",
      body: { displayName, ownerUsername, description, initialPassword },
    });
  },
  // `revision` becomes an If-Match precondition so a concurrent edit is
  // rejected with 409 instead of silently overwriting the other writer.
  update(
    id: string,
    patch: {
      displayName?: string;
      description?: string;
      settings?: Record<string, unknown>;
    },
    revision?: number,
  ) {
    return requestJson<TenantSummary>(
      `/api/v1/tenants/${encodeURIComponent(id)}`,
      {
        method: "PATCH",
        body: patch,
        headers: revision ? { "If-Match": String(revision) } : undefined,
      },
    );
  },
  suspend(id: string, reason?: string, suspendPolicy?: string) {
    return requestJson<TenantSummary>(
      `/api/v1/tenants/${encodeURIComponent(id)}/suspend`,
      {
        method: "POST",
        body: { reason, suspendPolicy },
      },
    );
  },
  resume(id: string) {
    return requestJson<TenantSummary>(
      `/api/v1/tenants/${encodeURIComponent(id)}/resume`,
      {
        method: "POST",
      },
    );
  },
  overview(id: string, signal?: AbortSignal) {
    return requestJson<TenantOverview>(
      `/api/v1/tenants/${encodeURIComponent(id)}/overview`,
      {
        signal,
      },
    );
  },
  events(id: string, limit?: number, signal?: AbortSignal) {
    return requestJson<ItemList<TenantEvent>>(
      withQuery(`/api/v1/tenants/${encodeURIComponent(id)}/events`, { limit }),
      { signal },
    );
  },
  members(id: string, signal?: AbortSignal) {
    return requestJson<ItemList<TenantMember>>(
      `/api/v1/tenants/${encodeURIComponent(id)}/members`,
      { signal },
    );
  },
  addMember(
    id: string,
    username: string,
    roles: string[],
    initialPassword?: string,
  ) {
    return requestJson<TenantMember>(
      `/api/v1/tenants/${encodeURIComponent(id)}/members`,
      {
        method: "POST",
        body: { username, roles, initialPassword },
      },
    );
  },
  updateMember(
    id: string,
    memberId: string,
    roles: string[],
    revision?: number,
  ) {
    return requestJson<TenantMember>(
      `/api/v1/tenants/${encodeURIComponent(id)}/members/${encodeURIComponent(memberId)}`,
      {
        method: "PATCH",
        body: { roles },
        headers: revision ? { "If-Match": String(revision) } : undefined,
      },
    );
  },
  removeMember(id: string, memberId: string) {
    return request(
      `/api/v1/tenants/${encodeURIComponent(id)}/members/${encodeURIComponent(memberId)}`,
      { method: "DELETE" },
    );
  },
  bindings(id: string, signal?: AbortSignal) {
    return requestJson<ItemList<UsageBinding>>(
      `/api/v1/tenants/${encodeURIComponent(id)}/usage-bindings`,
      { signal },
    );
  },
  allocateNode(id: string, name: string) {
    return requestJson<UsageBinding>(
      `/api/v1/tenants/${encodeURIComponent(id)}/usage-bindings`,
      {
        method: "POST",
        body: {
          resourceKind: "Node",
          resourceName: name,
          bindingType: "exclusive",
          allowedOperations: ["use", "schedule"],
        },
      },
    );
  },
  releaseBinding(id: string, bindingId: string) {
    return request(
      `/api/v1/tenants/${encodeURIComponent(id)}/usage-bindings/${encodeURIComponent(bindingId)}`,
      { method: "DELETE" },
    );
  },
  transferOwner(id: string, username: string) {
    return request(`/api/v1/tenants/${encodeURIComponent(id)}/owner`, {
      method: "POST",
      body: { username },
    });
  },
};

export const currentUserApi = {
  me(signal?: AbortSignal) {
    return requestJson<CurrentUser>("/api/v1/users/me", { signal });
  },
  setDefaultTenant(tenantId: string) {
    return request("/api/v1/users/me/default-tenant", {
      method: "PUT",
      body: { tenantId },
    });
  },
  rename(username: string) {
    return request("/api/v1/users/me", { method: "PATCH", body: { username } });
  },
  async changePassword(oldPassword: string, newPassword: string) {
    const { token } = await requestJson<{ token: string }>(
      "/api/v1/users/me/password",
      {
        method: "PATCH",
        body: { oldPassword, newPassword },
      },
    );
    if (!token)
      throw new Error(
        "Password changed but the session could not be refreshed",
      );
    sessionStorage.setItem(AUTH_TOKEN_KEY, token);
    sessionStorage.removeItem(PASSWORD_CHANGE_KEY);
  },
};

export interface UserSummary {
  id?: string;
  username?: string;
  displayName?: string;
  role?: string;
  createdAt?: string;
  tenantIds?: string[];
  active?: boolean;
}

export const usersApi = {
  list(signal?: AbortSignal) {
    return requestJson<ItemList<UserSummary>>("/api/v1/users", { signal });
  },
  create(username: string, password: string, displayName?: string) {
    return requestJson<UserSummary>("/api/v1/users", {
      method: "POST",
      body: { username, password, displayName },
    });
  },
  remove(username: string) {
    return request(`/api/v1/users/${encodeURIComponent(username)}`, {
      method: "DELETE",
    });
  },
};
const sshTenantHeader = "X-RLark-Tenant";

export const sshKeysApi = {
  async directory(signal?: AbortSignal, tenantID?: string) {
    const response = await request("/api/v1/ssh-user-keys", {
      signal,
      headers: tenantID ? { [sshTenantHeader]: tenantID } : undefined,
    });
    const resolved = response.headers.get(sshTenantHeader);
    if (!resolved || (tenantID && resolved !== tenantID)) {
      throw new Error("SSH key directory tenant could not be verified");
    }
    return {
      tenantID: resolved,
      keys: (await response.json()) as SSHKeyItem[],
    };
  },
  create(name: string, publicKey: string, tenantID: string) {
    return request("/api/v1/ssh-user-keys", {
      method: "POST",
      headers: { [sshTenantHeader]: tenantID },
      body: { name, public_key: publicKey },
    });
  },
  rename(id: string, name: string, tenantID: string) {
    return request(`/api/v1/ssh-user-keys/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: { [sshTenantHeader]: tenantID },
      body: { name },
    });
  },
  remove(id: string, tenantID: string) {
    return request(`/api/v1/ssh-user-keys/${encodeURIComponent(id)}`, {
      method: "DELETE",
      headers: { [sshTenantHeader]: tenantID },
    });
  },
};

export interface AccessScope {
  cluster_id: string;
  cluster_uid: string;
  tenant_id: string;
}
export interface AccessCredential extends AccessScope {
  legacy?: boolean;
  material?: boolean;
  id: string;
  profile: "agent" | "node-service";
  node_id?: string;
  runtime?: "Docker" | "Raw";
  serial_number: string;
  issued_at: string;
  expires_at: string;
  status: "valid" | "expired" | "pending" | "unknown" | "revoked";
}
export const certificatesApi = {
  async access(scope: AccessScope, signal: AbortSignal, cursor = "") {
    const params = new URLSearchParams({ ...scope });
    if (cursor) params.set("continue", cursor);
    const page = await requestJson<{
      items: AccessCredential[];
      continue: string;
      can_revoke: boolean;
    }>(`/api/v1/certificates/access?${params}`, { signal });
    for (const item of page.items) {
      if (
        (item.legacy
          ? item.profile !== "agent" ||
            scope.tenant_id !== "default" ||
            !!item.cluster_uid ||
            !!item.tenant_id
          : item.cluster_uid !== scope.cluster_uid ||
            item.tenant_id !== scope.tenant_id) ||
        item.cluster_id !== scope.cluster_id
      )
        throw new Error("Credential scope mismatch");
    }
    return {
      items: page.items,
      canRevoke: page.can_revoke,
      cursor: page.continue,
    };
  },
  revokeAccess(scope: AccessScope, id: string) {
    return requestJson<{ ok: boolean }>(
      `/api/v1/certificates/access/${encodeURIComponent(id)}/revoke?${new URLSearchParams({ ...scope })}`,
      { method: "POST" },
    );
  },
  async signNodeService(body: NodeServiceCertificateRequest) {
    const result = await requestJson<NodeServiceCertificate>(
      "/api/v1/certificates/node-service",
      {
        method: "POST",
        body,
      },
    );
    if (
      !result.ca_cert ||
      !result.node_cert ||
      !result.node_key ||
      !result.server_addr ||
      !result.serial_number ||
      result.cluster_id !== body.cluster_id ||
      result.cluster_uid !== body.cluster_uid ||
      result.tenant_id !== body.tenant_id ||
      result.node_id !== body.node_id ||
      result.runtime !== body.runtime
    ) {
      throw new Error(
        "Credential delivery is unconfirmed; verify the scope before explicitly issuing again.",
      );
    }
    return result;
  },
  list(signal?: AbortSignal) {
    return requestJson<AgentCertListItem[]>("/api/v1/certificates/agent", {
      signal,
    });
  },
  sign(clusterId: string, scope?: { uid?: string; tenantId?: string }) {
    return requestJson<SignAgentCertResponse>("/api/v1/certificates/agent", {
      method: "POST",
      body: {
        cluster_id: clusterId,
        cluster_uid: scope?.uid,
        tenant_id: scope?.tenantId,
      },
    });
  },
  get(clusterId: string, item?: AccessCredential) {
    const params = item
      ? new URLSearchParams({
          credential_id: item.id,
          ...(!item.legacy
            ? { cluster_uid: item.cluster_uid, tenant_id: item.tenant_id }
            : {}),
        })
      : null;
    return requestJson<SignAgentCertResponse>(
      `/api/v1/certificates/agent/${encodeURIComponent(clusterId)}${params ? `?${params}` : ""}`,
    );
  },
};

export interface NodeServiceCertificateRequest {
  cluster_id: string;
  cluster_uid: string;
  tenant_id: string;
  node_id: string;
  runtime: "Docker" | "Raw";
}

export interface NodeServiceCertificate extends NodeServiceCertificateRequest {
  ca_cert: string;
  node_cert: string;
  node_key: string;
  server_addr: string;
  serial_number: string;
}

export const imagesApi = {
  async list<T = unknown>() {
    const response = await requestJson<ItemList<T>>("/api/v1/images");
    return response.items ?? [];
  },
};

export const imageRegistriesApi = {
  list() {
    return requestJson<ImageRegistryItem[]>("/api/v1/image-registries");
  },
  create(body: object) {
    return request("/api/v1/image-registries", { method: "POST", body });
  },
  update(id: string, body: object) {
    return request(`/api/v1/image-registries/${encodeURIComponent(id)}`, {
      method: "PUT",
      body,
    });
  },
  remove(id: string) {
    return request(`/api/v1/image-registries/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },
};

export const storageClassesApi = {
  async list<T = StorageClassRecord>(cluster?: string) {
    const response = await requestJson<DataResponse<Record<string, T>>>(
      withQuery("/api/v1/storage/storageclass", { clusters: cluster }),
    );
    return response.data ?? {};
  },
  // providers 返回后端维护的提供商目录；value 是提交给后端的合法取值，
  // name 仅用于展示。前端不再硬编码该列表。
  async providers() {
    const response = await requestJson<
      DataResponse<Array<{ name: string; value: string }>>
    >("/api/v1/storage/storageclass/provider");
    return response.data ?? [];
  },
  create(body: object) {
    return request("/api/v1/storage/storageclass", { method: "POST", body });
  },
  update(name: string, body: object) {
    return request(`/api/v1/storage/storageclass/${encodeURIComponent(name)}`, {
      method: "PUT",
      body,
    });
  },
  remove(name: string) {
    return request(`/api/v1/storage/storageclass/${encodeURIComponent(name)}`, {
      method: "DELETE",
    });
  },
};

const storageObjectPath = (storageClass: string) =>
  `/api/v1/storage/storageclass/${encodeURIComponent(storageClass)}`;

export const storageObjectsApi = {
  list<T>(storageClass: string, prefix: string) {
    return requestJson<T>(
      withQuery(`${storageObjectPath(storageClass)}/list`, {
        prefix,
        maxKeys: 100,
      }),
    );
  },
  upload(storageClass: string, formData: FormData) {
    return request(`${storageObjectPath(storageClass)}/upload`, {
      method: "POST",
      body: formData,
    });
  },
  download<T>(storageClass: string, key: string) {
    return requestJson<T>(
      withQuery(
        `${storageObjectPath(storageClass)}/object/${encodeURIComponent(key)}`,
        { expire: 3600 },
      ),
    );
  },
  remove(storageClass: string, key: string) {
    return request(
      `${storageObjectPath(storageClass)}/object/${encodeURIComponent(key)}`,
      { method: "DELETE" },
    );
  },
};

export const addonsApi = {
  async catalog<T = unknown>() {
    const response = await requestJson<DataResponse<T[]>>("/api/v1/addons");
    return response.data ?? [];
  },
  async installed<T = unknown>(cluster?: string) {
    const response = await requestJson<DataResponse<T[]>>(
      withQuery("/api/v1/installed-addons", { cluster }),
    );
    return response.data ?? [];
  },
  install(clusterId: string, body: object) {
    return request(`/api/v1/clusters/${encodeURIComponent(clusterId)}/addons`, {
      method: "POST",
      body,
    });
  },
  update(clusterId: string, name: string, body: object) {
    return request(
      `/api/v1/clusters/${encodeURIComponent(clusterId)}/addons/${encodeURIComponent(name)}`,
      { method: "PUT", body },
    );
  },
  remove(clusterId: string, name: string) {
    return request(
      `/api/v1/clusters/${encodeURIComponent(clusterId)}/addons/${encodeURIComponent(name)}`,
      { method: "DELETE" },
    );
  },
};

export interface UpgradeJobItem {
  metadata: {
    name: string;
    annotations?: Record<string, string>;
    creationTimestamp?: string;
  };
  spec: {
    image: string;
    configPatch?: string;
    clusterNames?: string[];
    clusterSelector?: Record<string, string>;
    strategy?: {
      concurrency?: number;
      failureTolerate?: number;
      timeoutSeconds?: number;
      autoRollback?: boolean;
    };
  };
  status: {
    phase: string;
    totalClusters: number;
    upgradingClusters?: number;
    upgradedClusters: number;
    failedClusters: number;
    rollbackClusters: number;
    startTime?: string;
    completionTime?: string;
    conditions?: {
      cluster: string;
      status: string;
      reason?: string;
      targetImage: string;
      rollbackImage?: string;
      upgradeTime?: string;
    }[];
  };
}

export interface UpgradeJobCreateRequest {
  metadata?: {
    annotations?: Record<string, string>;
  };
  spec: {
    image: string;
    configPatch?: string;
    clusterSelector?: Record<string, string>;
    clusterNames?: string[];
    strategy?: {
      concurrency?: number;
      failureTolerate?: number;
      timeoutSeconds?: number;
      autoRollback?: boolean;
    };
  };
}

export const upgradeJobsApi = {
  async list(): Promise<UpgradeJobItem[]> {
    const response = await requestJson<{ items?: UpgradeJobItem[] }>(
      "/api/v1/upgrade-jobs",
    );
    return response.items ?? [];
  },
  async get(name: string): Promise<UpgradeJobItem> {
    return requestJson<UpgradeJobItem>(
      `/api/v1/upgrade-jobs/${encodeURIComponent(name)}`,
    );
  },
  create(body: UpgradeJobCreateRequest) {
    return requestJson<UpgradeJobItem>("/api/v1/upgrade-jobs", {
      method: "POST",
      body,
    });
  },
  remove(name: string) {
    return request(`/api/v1/upgrade-jobs/${encodeURIComponent(name)}`, {
      method: "DELETE",
    });
  },
};

export const terminalApi = {
  createSocket(podName: string) {
    const token = sessionStorage.getItem(AUTH_TOKEN_KEY);
    if (!token || !/^[A-Za-z0-9._-]+$/.test(token)) return null;
    const protocol = location.protocol === "https:" ? "wss:" : "ws:";
    // Require tab authentication even if a proxy strips the protocol header.
    const path = withQuery(`${resourcePath("pods", podName)}/terminal`, {
      tenant: readCurrentTenant(),
      auth: "tab",
    });
    return new WebSocket(`${protocol}//${location.host}${path}`, [
      "rlark.terminal.v1",
      `rlark.bearer.${token}`,
    ]);
  },
};

// --- Admin data-plane node management (unmanaged nodes, manage/unmanage) ---

export interface DataPlaneNodeSummary {
  name: string;
  labels?: Record<string, string>;
  addresses?: Array<{ type: string; address: string }>;
  ready: boolean;
  managed: boolean;
}

export interface ClusterDataPlaneNodes {
  cluster: string;
  namespace: string;
  error?: string;
  nodes?: DataPlaneNodeSummary[];
}

export const dataPlaneNodesApi = {
  async listAll(): Promise<ClusterDataPlaneNodes[]> {
    const response = await requestJson<{ clusters?: ClusterDataPlaneNodes[] }>(
      "/api/v1/data-plane-nodes",
    );
    return response.clusters ?? [];
  },
  async listForCluster(agentId: string): Promise<DataPlaneNodeSummary[]> {
    const response = await requestJson<{ nodes?: DataPlaneNodeSummary[] }>(
      `/api/v1/data-plane-nodes/${encodeURIComponent(agentId)}`,
    );
    return response.nodes ?? [];
  },
  manage(agentId: string, nodeName: string) {
    return requestJson<{ agentId: string; nodeName: string; enabled: boolean }>(
      `/api/v1/data-plane-nodes/${encodeURIComponent(agentId)}/nodes/${encodeURIComponent(nodeName)}/manage`,
      { method: "POST" },
    );
  },
  unmanage(agentId: string, nodeName: string) {
    return requestJson<{ agentId: string; nodeName: string; enabled: boolean }>(
      `/api/v1/data-plane-nodes/${encodeURIComponent(agentId)}/nodes/${encodeURIComponent(nodeName)}/unmanage`,
      { method: "POST" },
    );
  },
};
