import { useCallback, useEffect, useRef, useState } from "react";
import { RefreshCw, Plus, Search, KeyRound } from "lucide-react";
import type { ClusterSummary } from "../types";
import type { AccessCredential } from "../backend";
import { useConfirm } from "./ConfirmDialog";
import { certificatesApi } from "../backend";
import { resolveClusterClientID } from "../utils/enrollment";
import { Pagination, RefreshOverlay } from "./shared";

export function ClusterCredentialTable({
  cluster,
  zh,
  onIssue,
  onView,
  pending,
  issuing,
}: {
  cluster: ClusterSummary;
  zh: boolean;
  onIssue: () => void;
  onView: (item: AccessCredential) => void;
  issuing: boolean;
  pending: boolean;
}) {
  const { confirm: ask, confirmDialog } = useConfirm(zh);
  const clientID = resolveClusterClientID(cluster);
  const identityMissing =
    !clientID ||
    cluster.agentNamespaceConflict ||
    !cluster.uid ||
    !cluster.tenantId;
  const [items, setItems] = useState<AccessCredential[]>([]);
  // ClusterAccess keys this table by instance UID, tenant and logical ID.
  const [confirmed, setConfirmed] = useState(() => new Set<string>());
  const [canRevoke, setCanRevoke] = useState(false);
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [status, setStatus] = useState("all");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);
  const request = useRef<AbortController | null>(null);
  const [cursor, setCursor] = useState("");
  const refresh = useCallback(
    async (afterRevoke = false, next = "") => {
      if (identityMissing || !clientID || !cluster.uid || !cluster.tenantId)
        return;
      request.current?.abort();
      const controller = new AbortController();
      request.current = controller;
      setLoading(true);
      setError("");
      try {
        const result = await certificatesApi.access(
          {
            cluster_id: clientID,
            cluster_uid: cluster.uid,
            tenant_id: cluster.tenantId,
          },
          controller.signal,
          next,
        );
        if (!controller.signal.aborted) {
          setItems((previous) =>
            (next ? previous.concat(result.items) : result.items).sort(
              (a, b) => Date.parse(b.issued_at) - Date.parse(a.issued_at),
            ),
          );
          setCanRevoke((previous) => result.canRevoke && (!next || previous));
          setCursor(result.cursor);
          setPage(1);
        }
      } catch (e) {
        if (!controller.signal.aborted)
          setError(
            (afterRevoke
              ? zh
                ? "吊销成功，但列表刷新失败："
                : "Revoked, but refresh failed: "
              : "") + (e instanceof Error ? e.message : String(e)),
          );
      } finally {
        if (!controller.signal.aborted) setLoading(false);
      }
    },
    [clientID, cluster.uid, cluster.tenantId, identityMissing, zh],
  );
  useEffect(() => {
    if (!issuing) void refresh();
    return () => request.current?.abort();
  }, [refresh, issuing]);
  const revoke = async (item: AccessCredential) => {
    if (
      !clientID ||
      !cluster.uid ||
      !cluster.tenantId ||
      !(await ask({
        message: zh
          ? `吊销 ${item.node_id ?? clientID} 的凭据 ${item.id}？此操作不可撤销。`
          : `Revoke ${item.id} for ${item.node_id ?? clientID}? This cannot be undone.`,
      }))
    )
      return;
    setBusy(true);
    try {
      await certificatesApi.revokeAccess(
        {
          cluster_id: clientID,
          cluster_uid: cluster.uid,
          tenant_id: cluster.tenantId,
        },
        item.id,
      );
      setConfirmed((previous) => new Set(previous).add(item.id));
      await refresh(true);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  const statuses = {
    unknown: zh ? "未知" : "Unknown",
    valid: zh ? "有效期内" : "In date",
    pending: zh ? "尚未生效" : "Pending",
    revoked: zh ? "已吊销" : "Revoked",
    expired: zh ? "已过期" : "Expired",
  };
  const identityReason = zh
    ? "集群逻辑身份缺失或存在范围冲突；请刷新并核实集群"
    : "Cluster logical identity is missing or ambiguous; refresh and verify the cluster";
  const filtered = items
    .map((item) =>
      confirmed.has(item.id) && item.status !== "expired"
        ? { ...item, status: "revoked" as const }
        : item,
    )
    .filter((item) => status === "all" || status === item.status)
    .filter((item) =>
      `${item.cluster_id} ${item.node_id ?? ""} ${item.runtime ?? ""} ${item.id} ${item.serial_number}`
        .toLowerCase()
        .includes(query.toLowerCase()),
    );
  const currentPage = Math.min(
    page,
    Math.max(1, Math.ceil(filtered.length / pageSize)),
  );
  const rows = filtered.slice(
    (currentPage - 1) * pageSize,
    currentPage * pageSize,
  );
  const columns = [
    zh ? "节点 / 身份" : "Node / identity",
    zh ? "凭据标识" : "Credential",
    zh ? "签发时间" : "Issued",
    zh ? "到期时间" : "Expires",
    zh ? "状态" : "Status",
    zh ? "操作" : "Actions",
  ];
  return (
    <section className="credential-management-panel">
      <div className="credential-management-heading">
        <div>
          <span className="eyebrow">
            {zh ? "身份与凭据" : "Identity and credentials"}
          </span>
          <h3>{zh ? "接入凭据管理" : "Access credentials"}</h3>
        </div>
      </div>
      <div className="credential-management-toolbar">
        <label className="credential-search">
          <Search size={16} />
          <input
            aria-label={zh ? "搜索接入凭据" : "Search credentials"}
            placeholder={
              zh ? "搜索身份、指纹或序列号" : "Identity, fingerprint or serial"
            }
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setPage(1);
            }}
          />
        </label>
        <select
          aria-label={zh ? "凭据状态筛选" : "Credential status"}
          value={status}
          onChange={(e) => {
            setStatus(e.target.value);
            setPage(1);
          }}
        >
          <option value="all">{zh ? "全部状态" : "All statuses"}</option>
          {Object.entries(statuses).map(([key, label]) => (
            <option key={key} value={key}>
              {label}
            </option>
          ))}
        </select>
        <button
          className="secondary-button"
          disabled={identityMissing || loading || busy}
          onClick={() => void refresh()}
        >
          <RefreshCw size={14} />
          {zh ? "刷新列表" : "Refresh list"}
        </button>
        <button
          className="primary-button credential-add-button"
          disabled={pending || identityMissing || busy}
          title={identityMissing ? identityReason : undefined}
          aria-describedby={
            identityMissing ? "credential-identity-note" : undefined
          }
          onClick={onIssue}
        >
          <Plus size={15} />
          {zh ? "添加接入凭据" : "Add credential"}
        </button>
      </div>
      {cursor && (
        <p>
          {zh
            ? "搜索和筛选仅覆盖已加载记录。"
            : "Search and filters cover loaded records only."}{" "}
          <button
            className="secondary-button"
            disabled={busy || loading || identityMissing || !!error}
            onClick={() => void refresh(false, cursor)}
          >
            {zh ? "加载更多凭据" : "Load more credentials"}
          </button>
        </p>
      )}
      {identityMissing && (
        <p id="credential-identity-note" className="cert-error" role="alert">
          {identityReason}
        </p>
      )}
      {!error &&
        !loading &&
        items.some(
          (item) => item.status === "unknown" && confirmed.has(item.id),
        ) && (
          <p role="status">
            {zh
              ? "吊销状态查询暂时不可用。已确认吊销的凭据仍显示为已吊销，请稍后刷新。"
              : "Revocation status is temporarily unavailable. Confirmed revocations remain marked as revoked. Refresh later."}
          </p>
        )}
      {error && (
        <p className="cert-error" role="alert">
          {error}
          {items.length > 0 &&
            (zh
              ? " · 当前显示上次读取的记录，请刷新核实。"
              : " · Showing previously read records; refresh to verify.")}
        </p>
      )}
      <div
        className="credential-table-wrap credential-table-region"
        aria-busy={loading}
      >
        <table
          className={`credential-management-table${rows.length ? "" : " is-empty"}`}
        >
          <thead>
            <tr>
              {columns.map((text) => (
                <th key={text}>{text}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((item) => (
              <tr key={item.id}>
                <td data-label={columns[0]}>
                  <strong>
                    {item.node_id ?? (zh ? "集群 Agent" : "Cluster Agent")}
                  </strong>
                  <small>{item.runtime ?? item.cluster_id}</small>
                  {item.legacy && (
                    <small>
                      {zh
                        ? "旧凭据 · 未绑定集群实例"
                        : "Legacy · instance unverified"}
                    </small>
                  )}
                </td>
                <td data-label={columns[1]}>
                  <details>
                    <summary>{item.id.slice(0, 12)}…</summary>
                    <small style={{ overflowWrap: "anywhere" }}>
                      SHA-256: {item.id}
                      <br />
                      {zh ? "序列号" : "Serial"}: {item.serial_number}
                    </small>
                  </details>
                </td>
                <td data-label={columns[2]}>
                  {!item.legacy && item.issued_at
                    ? new Date(item.issued_at).toLocaleString(
                        zh ? "zh-CN" : "en-US",
                      )
                    : "—"}
                </td>
                <td data-label={columns[3]}>
                  {new Date(item.expires_at).toLocaleString(
                    zh ? "zh-CN" : "en-US",
                  )}
                </td>
                <td data-label={columns[4]}>
                  <span className="credential-status-unknown">
                    {statuses[item.status]}
                  </span>
                </td>
                <td>
                  <div className="credential-row-actions">
                    {item.profile === "agent" && item.material && (
                      <button
                        className="plain-button"
                        disabled={
                          pending ||
                          busy ||
                          loading ||
                          !!error ||
                          item.status === "revoked" ||
                          item.status === "expired"
                        }
                        onClick={() => onView(item)}
                      >
                        {zh ? "查看部署材料" : "View material"}
                      </button>
                    )}
                    <button
                      className="plain-button"
                      disabled={
                        !canRevoke ||
                        busy ||
                        loading ||
                        !!error ||
                        item.status === "expired" ||
                        item.status === "revoked"
                      }
                      onClick={() => void revoke(item)}
                    >
                      {zh ? "吊销" : "Revoke"}
                    </button>
                  </div>
                </td>
              </tr>
            ))}
            {!rows.length && (
              <tr>
                <td colSpan={6}>
                  <div className="credential-table-empty">
                    <KeyRound size={28} />
                    <h4>
                      {loading
                        ? zh
                          ? "正在读取凭据记录…"
                          : "Loading records…"
                        : error
                          ? zh
                            ? "凭据记录加载失败"
                            : "Credential records failed to load"
                          : query || status !== "all"
                            ? zh
                              ? "没有匹配的凭据"
                              : "No matching credentials"
                            : zh
                              ? "尚无保存的凭据记录"
                              : "No stored credentials"}
                    </h4>
                    {!loading && !identityMissing && !error && (
                      <p>
                        {query || status !== "all"
                          ? zh
                            ? "请调整搜索或状态筛选。"
                            : "Adjust search or status filters."
                          : zh
                            ? "仅显示当前集群实例的受管签发记录。"
                            : "Only managed issuances for this cluster instance are shown."}
                      </p>
                    )}
                  </div>
                </td>
              </tr>
            )}
          </tbody>
        </table>
        <RefreshOverlay
          visible={loading && items.length > 0}
          label={zh ? "正在刷新凭据记录" : "Refreshing credential records"}
        />
      </div>
      {filtered.length > 10 && (
        <Pagination
          page={currentPage}
          pageSize={pageSize}
          total={filtered.length}
          onPageChange={setPage}
          onPageSizeChange={(size) => {
            setPageSize(size);
            setPage(1);
          }}
          zh={zh}
        />
      )}
      <details className="credential-capability-note">
        <summary>{zh ? "凭据使用说明" : "About credentials"}</summary>
        <p id="credential-capability-note">
          {zh
            ? "仅列出当前实例的受管凭据。节点私钥仅交付一次。状态反映证书时间与吊销查询结果，不代表连接状态。吊销需要持久存储，重新签发不会吊销旧凭据。"
            : "Managed issuances for this instance only. Node keys are delivered once. Dates and revocation checks do not indicate connectivity. Revocation requires persistent storage. Reissuing does not revoke earlier credentials."}
        </p>
      </details>
      {confirmDialog}
    </section>
  );
}
