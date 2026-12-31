import { useState, useEffect, useRef } from "react";
import {
  CheckCircle2,
  CircleAlert,
  FileUp,
  KeyRound,
  Network,
  PlugZap,
  Trash2,
  Zap,
} from "lucide-react";
import {
  clusterAccessApi,
  type AccessAction,
  type AccessProfile,
} from "../backend";
import { ApiError } from "../api";
import { ModalDialog } from "./ModalDialog";
import { useConfirm } from "./ConfirmDialog";

export function ClusterRouting({
  id,
  uid,
  zh,
}: {
  id: string;
  uid?: string;
  zh: boolean;
}) {
  const [profile, setProfile] = useState<AccessProfile>();
  const [busy, setBusy] = useState<AccessAction>();
  const [error, setError] = useState("");
  const [tested, setTested] = useState(false);
  const [revision, refresh] = useState(0);
  const [editor, setEditor] = useState<"file" | "paste">();
  const [filename, setFilename] = useState("");
  const text = useRef<HTMLTextAreaElement>(null);
  const file = useRef<HTMLInputElement>(null);
  const { confirm, confirmDialog } = useConfirm(zh);
  const label = (cn: string, en: string) => (zh ? cn : en);
  const unavailable = label(
    "无法读取访问配置，请检查应用数据库。",
    "Cannot read access settings. Check application storage.",
  );
  const direct = profile?.mode === "direct";
  const configured = profile?.configured;
  const credentialLabel = configured
    ? label("更换凭证", "Replace credential")
    : label("配置凭证", "Configure credential");
  const close = () => {
    setEditor(undefined);
    setFilename("");
    setError("");
  };
  useEffect(() => {
    const controller = new AbortController();
    clusterAccessApi
      .get(id, controller.signal)
      .then((p) => {
        if (p.clusterID !== id || p.clusterUID !== uid)
          throw new Error("Cluster changed");
        if (!controller.signal.aborted) setProfile(p);
      })
      .catch(() => {
        if (!controller.signal.aborted) setError(unavailable);
      });
    return () => controller.abort();
  }, [id, uid, revision, unavailable]);
  const apply = async (action: AccessAction) => {
    if (!profile || busy) return;
    if (action === "delete" || action === "relay") {
      const deleting = action === "delete";
      if (
        !(await confirm({
          title: deleting
            ? label("删除访问配置？", "Delete access settings?")
            : label("切回标准访问？", "Switch to standard access?"),
          message: deleting
            ? label(
                `将删除 ${id} 的直连凭证并恢复标准访问。现有直连会话可能断开。`,
                `Remove the direct access credential for ${id} and restore standard access. Direct sessions may disconnect.`,
              )
            : label(
                "保留已保存的凭证。现有直连会话可能断开。",
                "Saved credentials are retained. Direct sessions may disconnect.",
              ),
          danger: deleting,
          confirmLabel: deleting
            ? label("删除配置", "Delete profile")
            : label("切回标准访问", "Use standard access"),
        }))
      )
        return;
    }
    setBusy(action);
    setError("");
    setTested(false);
    try {
      let content: string | undefined;
      if (action === "credential") {
        const f = file.current?.files?.[0];
        const tooLarge = () =>
          setError(
            label(
              "凭证大小不能超过 1 MiB。",
              "Credential must not exceed 1 MiB.",
            ),
          );
        if (f && f.size > 1048576) return tooLarge();
        content = f ? await f.text() : text.current?.value;
        if (!content?.trim())
          return setError(
            label(
              "请上传文件或粘贴 kubeconfig。",
              "Upload or paste a kubeconfig.",
            ),
          );
        if (new Blob([content]).size > 1048576) return tooLarge();
      }
      await clusterAccessApi.apply(profile, action, content);
      if (action === "test") {
        setTested(true);
        return;
      }
      close();
      setProfile(undefined);
      refresh((r) => r + 1);
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        close();
        setProfile(undefined);
        refresh((r) => r + 1);
        setError(
          label(
            "请确认配置版本和 Pod 落位后重试。",
            "Check the revision and Pod placement before retrying.",
          ),
        );
      } else if (e instanceof ApiError && e.status === 422) {
        setError(
          label(
            "集群拒绝访问，请检查凭证和日志、终端权限。",
            "The cluster denied access. Check credentials and log and terminal permissions.",
          ),
        );
      } else if (e instanceof ApiError && e.status === 502) {
        setError(
          label(
            "无法连接目标集群或检查超时，请检查网络后重试。",
            "The target cluster is unavailable or the check timed out. Check connectivity and retry.",
          ),
        );
      } else if (e instanceof ApiError && e.status === 503) {
        setError(
          label(
            "访问配置服务暂不可用，请稍后重试。",
            "Access settings are temporarily unavailable. Try again later.",
          ),
        );
      } else
        setError(
          label(
            "操作失败，请检查凭证、出站许可和集群权限。",
            "Check credentials, allowed endpoints and cluster permissions.",
          ),
        );
    } finally {
      setBusy(undefined);
    }
  };
  const issue = error && (
    <div className="cert-error" role="alert">
      {error}
    </div>
  );
  return (
    <section
      className="cluster-routing cluster-access-strip"
      aria-busy={!!busy}
    >
      <div className="cluster-access-head">
        <div>
          <span className="eyebrow">{label("服务访问", "Service access")}</span>
          <strong>
            {label("数据面服务访问方式", "Data plane service access")}
          </strong>
        </div>
        {profile ? (
          <div className="routing-actions">
            {configured && (
              <button
                type="button"
                disabled={!!busy}
                className="secondary-button"
                onClick={() => apply("test")}
              >
                <PlugZap size={15} />
                {busy === "test"
                  ? label("测试中…", "Testing…")
                  : label("测试连接", "Test connection")}
              </button>
            )}
            <button
              type="button"
              disabled={!!busy}
              className={configured ? "secondary-button" : "primary-button"}
              onClick={() => {
                setError("");
                setEditor("file");
              }}
            >
              <KeyRound size={15} />
              {credentialLabel}
            </button>
          </div>
        ) : (
          error && (
            <button
              className="secondary-button"
              onClick={() => {
                setError("");
                refresh((r) => r + 1);
              }}
            >
              {label("重试", "Retry")}
            </button>
          )
        )}
      </div>
      {profile ? (
        <>
          <div className="routing-modes">
            {(["relay", "direct"] as const).map((mode) => {
              const active = profile.mode === mode;
              const relay = mode === "relay";
              const Icon = relay ? Network : Zap;
              return (
                <div
                  key={mode}
                  className={`routing-mode${active ? " is-current" : ""}`}
                >
                  <span className="routing-icon">
                    <Icon size={19} />
                  </span>
                  <div className="routing-copy">
                    <div className="routing-title">
                      {relay
                        ? label("标准访问", "Standard access")
                        : label("直连访问", "Direct access")}
                      {active && (
                        <small>
                          <CheckCircle2 size={13} />
                          {label("当前方式", "Current")}
                        </small>
                      )}
                    </div>
                    <p className="routing-description">
                      {relay
                        ? label(
                            "默认方式，无需额外配置，适合日常使用。",
                            "The default for everyday use. No extra setup required.",
                          )
                        : label(
                            "适合频繁查看日志或使用交互终端的场景。",
                            "For frequent log viewing and interactive terminal use.",
                          )}
                    </p>
                  </div>
                  {!active && configured && (
                    <button
                      type="button"
                      disabled={!!busy}
                      className="routing-switch"
                      onClick={() => apply(mode)}
                    >
                      {busy === mode
                        ? label("切换中…", "Switching…")
                        : relay
                          ? label("切回标准访问", "Use standard access")
                          : label("启用直连", "Enable direct access")}
                    </button>
                  )}
                </div>
              );
            })}
          </div>
          <div className="routing-meta">
            <KeyRound size={14} />
            {configured
              ? label("已配置直连凭证", "Direct access credential saved")
              : label(
                  "启用直连前，请先配置凭证。",
                  "Configure a credential to enable direct access.",
                )}
            {tested && (
              <span role="status">
                <CheckCircle2 size={14} />
                {label(
                  `版本 ${profile.revision} 测试通过`,
                  `Revision ${profile.revision} passed`,
                )}
              </span>
            )}
            {configured && (
              <button
                type="button"
                className="routing-delete"
                disabled={!!busy}
                onClick={() => apply("delete")}
              >
                <Trash2 size={14} />
                {label("删除配置", "Delete profile")}
              </button>
            )}
          </div>
        </>
      ) : (
        !error && (
          <span role="status" className="cluster-access-note">
            {label("正在读取配置…", "Loading settings…")}
          </span>
        )
      )}
      {!editor && issue}
      {editor && (
        <ModalDialog
          className="routing-editor"
          title={`${credentialLabel} · ${id}`}
          pending={!!busy}
          closeLabel={label("关闭", "Close")}
          onClose={close}
          actions={
            <>
              <button
                type="button"
                disabled={!!busy}
                className="secondary-button"
                onClick={close}
              >
                {label("取消", "Cancel")}
              </button>
              <button
                type="button"
                className="primary-button"
                disabled={!!busy}
                onClick={() => apply("credential")}
              >
                {busy
                  ? label("保存中…", "Saving…")
                  : label("保存凭证", "Save credential")}
              </button>
            </>
          }
        >
          <div className="routing-form">
            <div className="sub-tabs">
              {(["file", "paste"] as const).map((tab) => (
                <button
                  type="button"
                  key={tab}
                  disabled={!!busy}
                  aria-pressed={editor === tab}
                  className={editor === tab ? "active" : ""}
                  onClick={() => {
                    if (editor !== tab) {
                      setEditor(tab);
                      setFilename("");
                      setError("");
                    }
                  }}
                >
                  {tab === "file"
                    ? label("上传文件", "Upload file")
                    : label("粘贴内容", "Paste text")}
                </button>
              ))}
            </div>
            {editor === "file" ? (
              <>
                <input
                  type="file"
                  hidden
                  ref={file}
                  onChange={(e) => setFilename(e.target.files?.[0]?.name ?? "")}
                />
                <button
                  type="button"
                  className="routing-upload"
                  disabled={!!busy}
                  onClick={() => file.current?.click()}
                >
                  <FileUp size={26} />
                  <strong>
                    {filename ||
                      label("选择 kubeconfig 文件", "Choose kubeconfig file")}
                  </strong>
                  <span>
                    {label("单个文件，最大 1 MiB", "One file, up to 1 MiB")}
                  </span>
                </button>
              </>
            ) : (
              <textarea
                aria-label="kubeconfig"
                disabled={!!busy}
                ref={text}
                rows={9}
                spellCheck={false}
                autoComplete="off"
                placeholder={label(
                  "粘贴完整的 kubeconfig 内容",
                  "Paste a complete kubeconfig",
                )}
              />
            )}
            <div className="routing-notice">
              <CircleAlert size={16} />
              {label(
                "凭证将以明文存储在应用数据库中。",
                "Credentials are stored in plaintext in the application database.",
              )}{" "}
              {direct
                ? label(
                    "更换凭证可能断开现有直连会话。",
                    "Replacing credentials may disconnect active sessions.",
                  )
                : label(
                    "保存后仍使用标准访问。",
                    "Saving keeps standard access active.",
                  )}
            </div>
            {issue}
          </div>
        </ModalDialog>
      )}
      {confirmDialog}
    </section>
  );
}
