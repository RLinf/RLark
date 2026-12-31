import type { ImageRegistryItem } from "../backend";
import { formatChinaDateTime } from "../utils/time.js";

export type ClusterOption = { id: string; name: string };

/** Show configured targets, independent of asynchronous delivery status. */
export function RegistryInfo({
  item,
  tenantName,
  clusters,
  zh,
}: {
  item: ImageRegistryItem;
  tenantName?: string;
  clusters: ClusterOption[] | null | undefined;
  zh: boolean;
}) {
  const { mode, clusters: selected } = item.clusterSelection;
  const modeLabel = {
    None: zh ? "仅保存" : "Stored only",
    Selected: zh ? "指定集群" : "Selected clusters",
    All: zh ? "所有可用集群" : "All available clusters",
  };
  const names = new Map(clusters?.map(({ id, name }) => [id, name]));
  const targets =
    mode === "Selected" ? selected : mode === "All" ? [...names.keys()] : [];
  const fields = [
    [zh ? "名称" : "Name", item.name],
    [zh ? "仓库地址" : "Registry", item.registry],
    [zh ? "用户名" : "Username", item.username],
    [
      zh ? "密码 / 访问令牌" : "Password / Access Token",
      zh ? "已配置，不展示原文" : "Configured, value hidden",
    ],
    [zh ? "所属租户" : "Tenant", tenantName || item.tenantID],
    [zh ? "分发模式" : "Distribution Mode", modeLabel[mode]],
    [zh ? "创建者" : "Created By", item.createdByUsername || item.createdBy],
    [zh ? "创建时间" : "Created At", formatChinaDateTime(item.createdAt)],
  ];
  function emptyTargets() {
    if (mode === "None") return zh ? "不分发" : "No distribution";
    if (clusters === undefined) return zh ? "加载中…" : "Loading…";
    if (clusters === null)
      return zh ? "暂时无法获取集群" : "Clusters unavailable";
    return zh ? "暂无可用集群" : "No available clusters";
  }
  return (
    <>
      <p className="storage-detail-section-copy">
        {zh
          ? "同租户用户均可使用。仅在分发范围内匹配镜像仓库地址，实际投递为异步操作。"
          : "Shared within the tenant. Registry matching is limited to the distribution scope. Delivery is asynchronous."}
      </p>
      <div className="node-detail-grid storage-detail-info-grid">
        {fields.map(([label, value]) => (
          <div key={label}>
            <span className="muted">{label}</span>
            <strong>{value || "—"}</strong>
          </div>
        ))}
        <div style={{ gridColumn: "1 / -1" }}>
          <span className="muted">
            {zh ? "分发集群" : "Distribution Clusters"}
          </span>
          {targets.length ? (
            <div className="storage-detail-badges">
              {targets.map((id) => (
                <span key={id} title={id} style={{ overflowWrap: "anywhere" }}>
                  {names.get(id) || id}
                </span>
              ))}
            </div>
          ) : (
            <strong>{emptyTargets()}</strong>
          )}
        </div>
      </div>
    </>
  );
}
