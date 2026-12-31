import { AdminTenantFilter } from "../components/AdminTenantFilter";
import { sshKeysApi, systemConfigApi, type SSHKeyItem } from "../backend";
import { ApiError, errorReason, requestJson } from "../api";
import { useCallback, useEffect, useRef, useState } from "react";
import {
  Plus,
  Trash2,
  Terminal,
  KeyRound,
  Copy as CopyIcon,
  Check,
  Pencil,
} from "lucide-react";
import type { Copy } from "../i18n";
import { formatChinaDateTime } from "../utils/time";
import { copyText } from "../utils/clipboard";
import {
  findSSHKeyDuplicate,
  sshKeyConflictMessage,
  sshKeyCreateConflict,
  workerSSHCommand,
} from "../utils/sshKeys";
import {
  ColumnFilterButton,
  compareSortValues,
  RefreshOverlay,
  PageToolbar,
  SortButton,
  useColumnFilter,
  type SortDirection,
} from "../components/shared";
import { ColumnFilterPopover } from "../components/ColumnFilterPopover";

export function SSHKeysPage({
  copy: c,
  admin = false,
}: {
  copy: Copy;
  admin?: boolean;
}) {
  const zh = c.nav.overview === "总览";
  const [tenantID, setTenantID] = useState("");
  const [tenants, setTenants] = useState<
    { id: string; displayName?: string; name?: string }[]
  >([]);
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    if (!admin) return;
    const controller = new AbortController();
    setError("");
    requestJson<{ items: typeof tenants }>("/api/v1/tenants", {
      signal: controller.signal,
    })
      .then(({ items }) => {
        if (!controller.signal.aborted) setTenants(items);
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) setError(String(err));
      });
    return () => controller.abort();
  }, [admin, retry]);

  return (
    <>
      {admin && (
        <div className="admin-resource-scope">
          <AdminTenantFilter
            tenants={tenants}
            value={tenantID}
            onChange={setTenantID}
            zh={zh}
          />
          {error ? (
            <span role="alert">
              {error}{" "}
              <button
                type="button"
                className="secondary-button"
                onClick={() => setRetry(retry + 1)}
              >
                {zh ? "重试" : "Retry"}
              </button>
            </span>
          ) : (
            !tenantID && (
              <p role="status" className="admin-resource-scope-hint">
                {zh
                  ? "请选择要查看 SSH 公钥的租户。"
                  : "Select a tenant to view its SSH keys."}
              </p>
            )
          )}
        </div>
      )}
      <div className="page-content resource-page">
        {(!admin || tenantID) && (
          <SSHKeyDirectory key={tenantID} copy={c} requestedTenant={tenantID} />
        )}
      </div>
    </>
  );
}

function SSHKeyDirectory({
  copy: c,
  requestedTenant,
}: {
  copy: Copy;
  requestedTenant: string;
}) {
  const zh = c.nav.overview === "总览";
  const [resolvedTenant, setResolvedTenant] = useState("");
  const readOnly = Boolean(requestedTenant);
  const [keys, setKeys] = useState<SSHKeyItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [showAdd, setShowAdd] = useState(false);
  const [keyName, setKeyName] = useState("");
  const [query, setQuery] = useState("");
  const [newKey, setNewKey] = useState("");
  const [editingKey, setEditingKey] = useState<SSHKeyItem | null>(null);
  const [adding, setAdding] = useState(false);
  const [copied, setCopied] = useState(false);
  const [copiedKey, setCopiedKey] = useState("");
  const [sort, setSort] = useState<{
    key: "added_at";
    direction: SortDirection;
  }>({ key: "added_at", direction: "desc" });
  // 公钥名称多选筛选；空数组 = 全部
  const [userFilter, setUserFilter] = useState<string[]>([]);
  const columnFilter = useColumnFilter();
  const toggleSort = (key: typeof sort.key) =>
    setSort((current) => ({
      key,
      direction:
        current.key === key && current.direction === "asc" ? "desc" : "asc",
    }));
  const userOptions = Array.from(new Set(keys.map((k) => k.name)))
    .sort()
    .map((v) => ({ value: v, label: v }));
  const filteredKeys = keys.filter((k) => {
    const queryHit = `${k.name} ${k.ownerId} ${k.public_key}`
      .toLowerCase()
      .includes(query.trim().toLowerCase());
    return queryHit && (userFilter.length === 0 || userFilter.includes(k.name));
  });
  const sortedKeys = [...filteredKeys].sort((a, b) =>
    compareSortValues(
      a[sort.key],
      b[sort.key],
      sort.direction,
      zh ? "zh-CN" : "en",
    ),
  );

  const pendingList = useRef<AbortController | null>(null);
  const pendingConflict = useRef<AbortController | null>(null);
  const clearFormError = () => {
    pendingConflict.current?.abort();
    setError("");
  };
  const fetchKeys = useCallback(async () => {
    pendingList.current?.abort();
    const controller = new AbortController();
    pendingList.current = controller;
    setLoading(true);
    setError("");
    try {
      const directory = await sshKeysApi.directory(
        controller.signal,
        requestedTenant,
      );
      if (controller.signal.aborted) return;
      setResolvedTenant(directory.tenantID);
      setKeys(directory.keys);
    } catch (e) {
      if (!controller.signal.aborted) {
        setResolvedTenant("");
        setKeys([]);
        setError(String(e));
      }
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  }, [requestedTenant]);

  useEffect(() => {
    fetchKeys();
    return () => {
      pendingList.current?.abort();
      pendingConflict.current?.abort();
    };
  }, [fetchKeys]);

  const handleAdd = async () => {
    if (!resolvedTenant || !keyName.trim() || (!editingKey && !newKey.trim()))
      return;

    const duplicate = findSSHKeyDuplicate(
      keyName,
      newKey,
      keys.filter((k) => k.id !== editingKey?.id),
    );
    if (duplicate) {
      setError(sshKeyConflictMessage(duplicate, zh));
      return;
    }

    const controller = new AbortController();
    pendingConflict.current = controller;
    setAdding(true);
    setError("");
    try {
      if (editingKey)
        await sshKeysApi.rename(editingKey.id, keyName.trim(), resolvedTenant);
      else
        await sshKeysApi.create(keyName.trim(), newKey.trim(), resolvedTenant);
      setNewKey("");
      setEditingKey(null);
      setKeyName("");
      setShowAdd(false);
      if (!pendingList.current?.signal.aborted) fetchKeys();
    } catch (e) {
      if (controller.signal.aborted) return;
      if (!(e instanceof ApiError && e.status === 409)) {
        setError(String(e));
        return;
      }
      const conflict = editingKey
        ? "rename"
        : sshKeyCreateConflict(errorReason(e.body));
      if (!controller.signal.aborted)
        setError(sshKeyConflictMessage(conflict, zh));
    } finally {
      setAdding(false);
    }
  };

  const handleDelete = async (key: SSHKeyItem) => {
    if (
      !confirm(zh ? `确认删除公钥“${key.name}”？` : `Delete key “${key.name}”?`)
    )
      return;
    try {
      await sshKeysApi.remove(key.id, resolvedTenant);
      if (!pendingList.current?.signal.aborted) fetchKeys();
    } catch (e) {
      setError(String(e));
    }
  };

  const [sshConfig, setSSHConfig] = useState<{
    sshJumpHost: string;
    sshJumpPort: string;
  } | null>(null);
  useEffect(() => {
    systemConfigApi
      .get()
      .then((d) => {
        setSSHConfig({
          sshJumpHost: d.ssh?.jumpHost || d.sshJumpHost || "",
          sshJumpPort: d.ssh?.jumpPort || d.sshJumpPort || "",
        });
      })
      .catch(() => {});
  }, []);
  const ownerId = !readOnly && keys[0]?.ownerId;
  const sshCommand =
    ownerId && resolvedTenant
      ? workerSSHCommand(
          sshConfig?.sshJumpHost,
          sshConfig?.sshJumpPort,
          resolvedTenant,
          undefined,
          ownerId,
        )
      : "";

  const handleCopy = async () => {
    if (!(await copyText(sshCommand))) return;
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  const handleCopyKey = async (id: string, publicKey: string) => {
    if (!(await copyText(publicKey))) return;
    setCopiedKey(id);
    setTimeout(() => setCopiedKey(""), 2000);
  };

  return (
    <>
      <div className="section-heading">
        <div>
          <span className="eyebrow">
            <Terminal size={13} />
            {zh ? "SSH 公钥" : "SSH Keys"}
          </span>
          <h2>
            {readOnly
              ? zh
                ? "成员 SSH 公钥"
                : "Member SSH Keys"
              : zh
                ? "我的 SSH 公钥"
                : "My SSH Keys"}
          </h2>
          <p>
            {readOnly
              ? zh
                ? "查看所选租户成员的公钥。"
                : "View the public keys of the selected tenant’s members."
              : zh
                ? "为当前账号添加设备公钥，连接已授权的 Worker。"
                : "Add device keys to your account to connect to authorized Workers."}
          </p>
          {resolvedTenant && <code>{resolvedTenant}</code>}
        </div>
        {!readOnly && (
          <div className="section-actions">
            <button
              className="primary-button"
              disabled={!resolvedTenant || loading}
              onClick={() => {
                setKeyName("");
                setNewKey("");
                setEditingKey(null);
                setShowAdd(true);
                setError("");
              }}
            >
              <Plus size={16} />
              {zh ? "添加公钥" : "Add Key"}
            </button>
          </div>
        )}
      </div>

      <section
        className="storage-overview-grid"
        aria-label={zh ? "SSH 概况" : "SSH Overview"}
      >
        <div className="storage-overview-card purple">
          <span>
            <KeyRound size={18} />
          </span>
          <div>
            <small>{zh ? "已添加公钥" : "Added Keys"}</small>
            <strong>{keys.length}</strong>
            <em>{zh ? "个公钥可用" : "public keys available"}</em>
          </div>
        </div>
        {!readOnly && (
          <div className="storage-overview-card green">
            <span>
              <Terminal size={18} />
            </span>
            <div>
              <small>{zh ? "连接账号 ID" : "Account ID"}</small>
              <strong>{ownerId || "—"}</strong>
            </div>
          </div>
        )}
        {!readOnly && (
          <div className="storage-overview-card orange">
            <span>
              <Terminal size={18} />
            </span>
            <div>
              <small>{zh ? "连接命令" : "Connect Command"}</small>
              <div
                style={{
                  display: "flex",
                  alignItems: "center",
                  gap: 8,
                  marginTop: 4,
                }}
              >
                <code
                  style={{
                    fontSize: 11,
                    fontFamily: "var(--font-mono, monospace)",
                    color: "var(--ink)",
                    overflow: "hidden",
                    textOverflow: "ellipsis",
                    whiteSpace: "nowrap",
                    maxWidth: 280,
                  }}
                >
                  {sshCommand || (zh ? "暂无可用命令" : "No command available")}
                </code>
                <button
                  className={
                    copied ? "icon-button copy-confirmed" : "icon-button"
                  }
                  title={
                    copied ? (zh ? "已复制" : "Copied") : zh ? "复制" : "Copy"
                  }
                  aria-label={
                    copied
                      ? zh
                        ? "连接命令已复制"
                        : "Connect command copied"
                      : zh
                        ? "复制连接命令"
                        : "Copy connect command"
                  }
                  disabled={!sshCommand}
                  onClick={handleCopy}
                  style={{ flexShrink: 0 }}
                >
                  {copied ? <Check size={14} /> : <CopyIcon size={14} />}
                </button>
              </div>
            </div>
          </div>
        )}
      </section>

      <PageToolbar
        placeholder={
          zh ? "搜索公钥名称或内容..." : "Search key name or content..."
        }
        value={query}
        onChange={setQuery}
        count={filteredKeys.length}
        copy={c}
        onRefresh={fetchKeys}
        refreshing={loading}
      />

      {showAdd && (
        // 表单内容无法恢复，遮罩点击不关闭弹层；关闭入口为右上角按钮和取消按钮。
        <div className="modal-backdrop storage-create-backdrop">
          <section
            className="modal storage-create-modal"
            role="dialog"
            aria-modal="true"
          >
            <div className="modal-head storage-create-head">
              <div>
                <strong>
                  {editingKey
                    ? zh
                      ? "重命名公钥"
                      : "Rename SSH Key"
                    : zh
                      ? "添加 SSH 公钥"
                      : "Add SSH Public Key"}
                </strong>
                {!editingKey && (
                  <small>
                    {zh
                      ? "粘贴你的公钥内容，支持 ssh-ed25519、ssh-rsa 等格式"
                      : "Paste your public key. Supports ssh-ed25519, ssh-rsa, etc."}
                  </small>
                )}
              </div>
            </div>
            <div
              className="storage-create-form"
              style={{ background: "transparent", padding: "18px 20px" }}
            >
              <div className="form-section">
                <strong>{zh ? "公钥信息" : "Key Info"}</strong>
                <div
                  className="form-grid"
                  style={{ gridTemplateColumns: "1fr" }}
                >
                  <label>
                    {zh ? "公钥名称" : "key name"}
                    <input
                      value={keyName}
                      onChange={(e) => {
                        setKeyName(e.target.value);
                        clearFormError();
                      }}
                      maxLength={128}
                      placeholder={zh ? "例如：工作电脑" : "e.g. Work laptop"}
                    />
                  </label>
                </div>
                {!editingKey && (
                  <div
                    className="form-grid"
                    style={{ marginTop: 16, gridTemplateColumns: "1fr" }}
                  >
                    <label>
                      {zh ? "公钥内容" : "Public Key"}
                      <textarea
                        value={newKey}
                        onChange={(e) => {
                          setNewKey(e.target.value);
                          clearFormError();
                        }}
                        placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI... or ssh-rsa AAAAB3NzaC1yc2EAAAADAQAB..."
                        rows={4}
                      />
                    </label>
                  </div>
                )}
              </div>
              {error && (
                <div className="form-error-banner" role="alert">
                  {error}
                </div>
              )}
              <div
                className="form-actions"
                style={{
                  position: "static",
                  margin: 0,
                  padding: 0,
                  borderTop: "none",
                  background: "transparent",
                  backdropFilter: "none",
                }}
              >
                <button
                  type="button"
                  className="secondary-button"
                  onClick={() => {
                    setShowAdd(false);
                    setNewKey("");
                    clearFormError();
                  }}
                >
                  {zh ? "取消" : "Cancel"}
                </button>
                <button
                  type="button"
                  className="primary-button"
                  onClick={handleAdd}
                  disabled={
                    adding ||
                    !resolvedTenant ||
                    !keyName.trim() ||
                    (!editingKey && !newKey.trim())
                  }
                >
                  {adding
                    ? zh
                      ? "保存中…"
                      : "Saving…"
                    : editingKey
                      ? zh
                        ? "保存"
                        : "Save"
                      : zh
                        ? "确认添加"
                        : "Add"}
                </button>
              </div>
            </div>
          </section>
        </div>
      )}

      {error && !showAdd && (
        <div className="cert-error" style={{ marginBottom: 12 }}>
          {error}
        </div>
      )}

      <section
        className={`table-panel refreshable-region${loading ? " is-refreshing" : ""}`}
        aria-busy={loading}
      >
        <div className="storage-table-heading">
          <div>
            <strong>{zh ? "公钥列表" : "SSH Keys"}</strong>
            <small>
              {zh
                ? "管理用于 SSH 登录的公钥"
                : "Manage public keys for SSH access"}
            </small>
          </div>
          <span>
            {zh
              ? `共 ${filteredKeys.length} 项`
              : `${filteredKeys.length} items`}
          </span>
        </div>
        {filteredKeys.length === 0 ? (
          <p className="muted" style={{ padding: "20px" }}>
            {loading
              ? zh
                ? "加载中…"
                : "Loading…"
              : zh
                ? "暂无公钥"
                : "No SSH keys found"}
          </p>
        ) : (
          <table>
            <thead>
              <tr>
                <th>
                  <ColumnFilterButton
                    label={zh ? "公钥名称" : "key name"}
                    selectedCount={userFilter.length}
                    onClick={columnFilter.openFor("user")}
                  />
                </th>
                {readOnly && <th>{zh ? "成员 ID" : "Member ID"}</th>}
                <th>{zh ? "公钥" : "Public Key"}</th>
                <th>
                  <SortButton
                    label={zh ? "添加时间" : "Added"}
                    active={sort.key === "added_at"}
                    direction={sort.direction}
                    onClick={() => toggleSort("added_at")}
                  />
                </th>
                {!readOnly && (
                  <th className="table-actions-col">
                    {zh ? "操作" : "Actions"}
                  </th>
                )}
              </tr>
            </thead>
            <tbody>
              {sortedKeys.map((k) => {
                const keyId = k.id;
                const isCopied = copiedKey === keyId;
                return (
                  <tr key={keyId}>
                    <td style={{ fontWeight: 500 }}>{k.name}</td>
                    {readOnly && <td>{k.ownerId || "—"}</td>}
                    <td>
                      <div
                        style={{
                          display: "flex",
                          alignItems: "center",
                          gap: 8,
                        }}
                      >
                        <code
                          title={k.public_key}
                          style={{
                            fontFamily: "var(--font-mono, monospace)",
                            fontSize: 12,
                            maxWidth: 360,
                            overflow: "hidden",
                            textOverflow: "ellipsis",
                            whiteSpace: "nowrap",
                            cursor: "help",
                          }}
                        >
                          {k.public_key}
                        </code>
                        <button
                          className={
                            isCopied
                              ? "icon-button copy-confirmed"
                              : "icon-button"
                          }
                          title={
                            isCopied
                              ? zh
                                ? "已复制"
                                : "Copied"
                              : zh
                                ? "复制公钥"
                                : "Copy key"
                          }
                          aria-label={
                            isCopied
                              ? zh
                                ? "公钥已复制"
                                : "Public key copied"
                              : zh
                                ? "复制公钥"
                                : "Copy key"
                          }
                          onClick={() => handleCopyKey(keyId, k.public_key)}
                          style={{ flexShrink: 0 }}
                        >
                          {isCopied ? (
                            <Check size={14} />
                          ) : (
                            <CopyIcon size={14} />
                          )}
                        </button>
                      </div>
                    </td>
                    <td className="muted">{formatChinaDateTime(k.added_at)}</td>
                    {!readOnly && (
                      <td className="table-actions-col">
                        <div className="row-actions">
                          <button
                            type="button"
                            className="icon-button"
                            title={zh ? "重命名" : "Rename"}
                            aria-label={zh ? "重命名" : "Rename"}
                            onClick={() => {
                              setEditingKey(k);
                              setKeyName(k.name);
                              setNewKey("");
                              setShowAdd(true);
                              setError("");
                            }}
                          >
                            <Pencil size={15} />
                          </button>
                          <button
                            type="button"
                            className="icon-button danger"
                            title={zh ? "删除" : "Delete"}
                            aria-label={zh ? "删除" : "Delete"}
                            onClick={() => handleDelete(k)}
                          >
                            <Trash2 size={15} />
                          </button>
                        </div>
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
        <RefreshOverlay
          visible={loading}
          label={zh ? "正在刷新 SSH 公钥列表" : "Refreshing SSH key list"}
        />
      </section>
      {columnFilter.openKey === "user" && (
        <ColumnFilterPopover
          label={zh ? "公钥名称" : "key name"}
          options={userOptions}
          selected={userFilter}
          onChange={setUserFilter}
          anchorRect={columnFilter.anchorRect}
          onClose={columnFilter.close}
          zh={zh}
        />
      )}
    </>
  );
}
