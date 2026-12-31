import { useEffect, useState } from "react";
import {
  ArrowLeft,
  Check,
  Copy as CopyIcon,
  Server,
  Users,
} from "lucide-react";
import { nodesApi, tenantsApi } from "../backend";
import type { Copy } from "../i18n";
import type { CRDNode } from "../types";
import { categoryLabels, getNodeCategories } from "../utils/nodes";
import { copyText } from "../utils/clipboard";
import { formatChinaDateTime } from "../utils/time";
import {
  activeNodeBindings,
  type TenantSummary,
  type TenantMember,
  type TenantStatus,
} from "../utils/tenant";
import { tenantRoleLabels } from "../utils/tenantRoleLabels";

export function TenantStatusBadge({
  status,
  zh,
}: {
  status?: TenantStatus;
  zh: boolean;
}) {
  const value = status ?? "Active";
  const label: Record<TenantStatus, string> = {
    Active: "正常",
    Suspended: "已暂停",
    Deleting: "删除中",
  };
  const tone =
    value === "Active"
      ? "online"
      : value === "Suspended"
        ? "pending"
        : "deleting";
  return (
    <span className={`status status-${tone}`}>
      <i aria-hidden="true" />
      {zh ? label[value] || value : value}
    </span>
  );
}

export function AdminTenantDetail({
  copy: c,
  tenantID,
  onBack,
}: {
  copy: Copy;
  tenantID: string;
  onBack: () => void;
}) {
  const zh = c.nav.overview === "总览";
  const [tenant, setTenant] = useState<TenantSummary>();
  const [members, setMembers] = useState<TenantMember[]>();
  const [nodes, setNodes] = useState<CRDNode[]>();
  const [category, setCategory] = useState("");
  const [cluster, setCluster] = useState("");
  const [error, setError] = useState("");
  const [memberError, setMemberError] = useState("");
  const [nodeError, setNodeError] = useState("");
  const [copied, setCopied] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    const signal = controller.signal;
    const read = async <T,>(
      request: Promise<T>,
      onSuccess: (data: T) => void,
      onError: (message: string) => void,
    ) => {
      try {
        const value = await request;
        if (!signal.aborted) onSuccess(value);
      } catch (err) {
        if (!signal.aborted) onError(String(err));
      }
    };
    void read(tenantsApi.get(tenantID, signal), setTenant, setError);
    void read(
      tenantsApi.members(tenantID, signal),
      (result) => setMembers(result.items ?? []),
      setMemberError,
    );
    const allocatedNodes = async () => {
      const bindings = await tenantsApi.bindings(tenantID, signal);
      const names = new Set(
        activeNodeBindings(bindings.items ?? []).map(
          (binding) => binding.resourceName,
        ),
      );
      if (signal.aborted || !names.size) return [];
      const inventory = await nodesApi.list();
      return inventory.filter((node) => names.has(node.metadata.name));
    };
    void read(allocatedNodes(), setNodes, setNodeError);
    return () => controller.abort();
  }, [tenantID]);

  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(""), 2000);
    return () => window.clearTimeout(timer);
  }, [copied]);

  const filtered = (nodes || []).filter(
    (node) =>
      (!cluster || node.metadata.namespace === cluster) &&
      (!category || getNodeCategories(node).some((key) => key === category)),
  );
  const loadingLabel = zh ? "加载中…" : "Loading…";
  const allocatedNodes = zh ? "已分配的节点" : "Allocated nodes";
  return (
    <section className="page-content resource-page admin-tenants-page">
      <button
        className="plain-button back-button"
        type="button"
        onClick={onBack}
      >
        <ArrowLeft size={15} aria-hidden="true" />{" "}
        {zh ? "返回租户列表" : "Back to tenants"}
      </button>
      <div className="section-heading">
        <h2>{tenant?.displayName || tenantID}</h2>
        {tenant && <TenantStatusBadge status={tenant.status} zh={zh} />}
      </div>
      {error && (
        <p className="cert-error" role="alert">
          {error}
        </p>
      )}
      {!tenant && !error && (
        <p className="muted" role="status">
          {loadingLabel}
        </p>
      )}
      {tenant && (
        <>
          <dl className="panel admin-tenant-facts">
            <div>
              <dt>{c.tenant.tenantId}</dt>
              <dd>
                <code>{tenantID}</code>
              </dd>
            </div>
            <div>
              <dt>{c.tenant.ownerUsername}</dt>
              <dd>{tenant.ownerUsername || "—"}</dd>
            </div>
            <div>
              <dt>{c.tenant.createdAt}</dt>
              <dd>{formatChinaDateTime(tenant.createdAt)}</dd>
            </div>
            <div>
              <dt>{c.tenant.description}</dt>
              <dd>{tenant.description || "—"}</dd>
            </div>
          </dl>
          <section
            className="panel admin-tenant-section"
            aria-labelledby="admin-tenant-members"
          >
            <h3 id="admin-tenant-members">
              <Users size={17} aria-hidden="true" /> {c.tenant.membersTitle}
            </h3>
            <div className="admin-tenant-table-scroll">
              <table aria-labelledby="admin-tenant-members">
                <thead>
                  <tr>
                    <th scope="col">{c.tenant.userName}</th>
                    <th scope="col">{c.tenant.userId}</th>
                    <th scope="col">{c.tenant.memberRoles}</th>
                    <th scope="col">{c.tenant.createdAt}</th>
                  </tr>
                </thead>
                <tbody>
                  {members?.map((member) => (
                    <tr key={member.id}>
                      <td>
                        <strong className="admin-tenant-name">
                          {member.username || "—"}
                        </strong>
                      </td>
                      <td>
                        <div className="admin-tenant-id">
                          <code>{member.subjectId}</code>
                          <button
                            type="button"
                            className="icon-button"
                            title={c.tenant.copyId}
                            aria-label={`${c.tenant.copyId} ${member.subjectId}`}
                            onClick={async () => {
                              if (await copyText(member.subjectId))
                                setCopied(member.subjectId);
                            }}
                          >
                            {copied === member.subjectId ? (
                              <Check size={13} />
                            ) : (
                              <CopyIcon size={13} />
                            )}
                          </button>
                        </div>
                      </td>
                      <td>{tenantRoleLabels(member.roles, c)}</td>
                      <td>
                        {formatChinaDateTime(
                          member.createdAt ?? member.joinedAt,
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {memberError && (
              <p className="cert-error" role="alert">
                {memberError}
              </p>
            )}
            {!memberError && !members?.length && (
              <p className="admin-tenant-empty" role="status">
                {members ? c.tenant.noMembers : loadingLabel}
              </p>
            )}
          </section>
          <section
            className="panel admin-tenant-section"
            aria-labelledby="admin-tenant-nodes"
          >
            <div className="admin-tenant-section-head">
              <h3 id="admin-tenant-nodes">
                <Server size={17} aria-hidden="true" /> {allocatedNodes}
              </h3>
              <div className="admin-tenant-filters">
                <label className="toolbar-filter">
                  {zh ? "类型" : "Type"}
                  <select
                    value={category}
                    onChange={(e) => setCategory(e.target.value)}
                  >
                    <option value="">{zh ? "全部" : "All"}</option>
                    {Object.entries(categoryLabels).map(([key, label]) => (
                      <option key={key} value={key}>
                        {zh ? label.zh : label.en}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="toolbar-filter">
                  {zh ? "所属集群" : "Cluster"}
                  <select
                    value={cluster}
                    onChange={(e) => setCluster(e.target.value)}
                  >
                    <option value="">{zh ? "全部" : "All"}</option>
                    {[...new Set(nodes?.map((n) => n.metadata.namespace))]
                      .filter(Boolean)
                      .sort()
                      .map((ns) => (
                        <option key={ns}>{ns}</option>
                      ))}
                  </select>
                </label>
              </div>
            </div>
            <div className="admin-tenant-table-scroll">
              <table aria-labelledby="admin-tenant-nodes">
                <thead>
                  <tr>
                    <th scope="col">{zh ? "节点名称" : "Node"}</th>
                    <th scope="col">{zh ? "类型" : "Type"}</th>
                    <th scope="col">{zh ? "所属集群" : "Cluster"}</th>
                  </tr>
                </thead>
                <tbody>
                  {filtered.map((node) => (
                    <tr
                      key={node.metadata.namespace + "/" + node.metadata.name}
                    >
                      <td>
                        <strong className="admin-tenant-name">
                          {node.metadata.name}
                        </strong>
                      </td>
                      <td>
                        {getNodeCategories(node)
                          .map((k) => categoryLabels[k][zh ? "zh" : "en"])
                          .join(", ") || "—"}
                      </td>
                      <td>{node.metadata.namespace}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {nodeError && (
              <p className="cert-error" role="alert">
                {nodeError}
              </p>
            )}
            {!nodeError && !filtered.length && (
              <p className="admin-tenant-empty" role="status">
                {!nodes
                  ? loadingLabel
                  : nodes.length
                    ? zh
                      ? "没有符合筛选条件的节点"
                      : "No matching nodes"
                    : zh
                      ? "暂无已分配的节点"
                      : "No nodes allocated"}
              </p>
            )}
          </section>
        </>
      )}
      <span role="status" className="sr-only">
        {copied && c.account.copied}
      </span>
    </section>
  );
}
