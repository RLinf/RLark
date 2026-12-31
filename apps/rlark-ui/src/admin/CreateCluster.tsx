import { useEffect, useRef, useState } from "react";
import { Shield } from "lucide-react";
import type { Lang } from "../i18n";
import type { ClusterSummary, SignAgentCertResponse } from "../types";
import {
  certificatesApi,
  clustersApi,
  systemConfigApi,
  type DeploymentConfig,
} from "../backend";
import { creationFailureOutcome, signingFailureOutcome } from "../api";
import { buildDeployYaml } from "../utils/deployYaml";
import { validClusterID } from "../utils/enrollment";
import { SensitiveText } from "../components/SensitiveText";
import { NodeEditorDialog } from "../components/NodeEditorDialog";
import { useConfirm } from "../components/ConfirmDialog";

type FailureOutcome = "rejected" | "failed" | "conflict" | "unconfirmed";

export function CreateClusterPage({
  lang,
  onSelectCluster,
  onClose,
  initialClusterID,
  scope,
}: {
  lang: Lang;
  onSelectCluster?: (id: string) => void;
  onClose?: () => void;
  initialClusterID?: string;
  scope?: ClusterSummary;
}) {
  const zh = lang === "zh";
  const { confirm: ask, confirmDialog } = useConfirm(zh);
  const [clusterID, setClusterID] = useState(initialClusterID ?? "");
  const [mode, setMode] = useState<"ClusterAgent" | "NodeOnly">("ClusterAgent");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [failure, setFailure] = useState<FailureOutcome>();
  const [created, setCreated] = useState<ClusterSummary>();
  const [credential, setCredential] = useState<SignAgentCertResponse>();
  const [deployment, setDeployment] = useState<DeploymentConfig>();
  const [configError, setConfigError] = useState("");
  const [configAttempt, setConfigAttempt] = useState(0);
  const submitting = useRef(false);
  const needsGuard =
    !!credential ||
    failure === "unconfirmed" ||
    (!created && !initialClusterID && (!!clusterID || mode !== "ClusterAgent"));
  const close = async () => {
    if (pending) return;
    if (
      needsGuard &&
      !(await ask({
        message: zh
          ? "关闭并放弃当前表单或部署文本？请确认已保存所需材料。"
          : "Close and discard this form or deployment text? Save required materials first.",
        confirmLabel: zh ? "关闭并放弃" : "Close and discard",
        danger: true,
      }))
    )
      return;
    onClose?.();
  };
  useEffect(() => {
    if (!initialClusterID) return;
    let active = true;
    systemConfigApi
      .get({ refresh: true })
      .then((config) => {
        if (active) setDeployment(config.deployment || {});
      })
      .catch(() => {
        if (active)
          setConfigError(
            zh
              ? "部署默认配置加载失败，请刷新页面后再签发。"
              : "Deployment defaults could not be loaded. Reload before issuing.",
          );
      });
    return () => {
      active = false;
    };
  }, [zh, initialClusterID, configAttempt]);
  const submit = async () => {
    if (submitting.current || created || credential) return;
    const id = clusterID.trim();
    if (!validClusterID(id)) {
      setFailure("rejected");
      setError(
        zh
          ? "使用小写字母、数字和连字符，最长 57 个字符，首尾必须为字母或数字。"
          : "Use up to 57 lowercase letters, digits and hyphens; start and end with a letter or digit.",
      );
      return;
    }
    if (initialClusterID && !deployment) return;
    submitting.current = true;
    setPending(true);
    setError("");
    setFailure(undefined);
    try {
      if (initialClusterID)
        setCredential(await certificatesApi.sign(id, scope));
      else setCreated(await clustersApi.create(id, mode));
    } catch (e) {
      if (initialClusterID) {
        const outcome = signingFailureOutcome(e);
        setFailure(
          outcome === "rejected"
            ? "rejected"
            : outcome === "unconfirmed"
              ? "unconfirmed"
              : "failed",
        );
      } else {
        setFailure(creationFailureOutcome(e));
      }
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      submitting.current = false;
      setPending(false);
    }
  };
  return (
    <>
      <NodeEditorDialog
        closeLabel={zh ? "关闭" : "Close"}
        title={
          initialClusterID
            ? zh
              ? "签发集群接入凭据"
              : "Issue cluster credential"
            : zh
              ? "创建集群"
              : "Create cluster"
        }
        pending={pending}
        dirty={needsGuard}
        onClose={() => void close()}
        actions={
          <>
            <button
              className="secondary-button"
              disabled={pending}
              onClick={() => void close()}
            >
              {created || credential
                ? zh
                  ? "关闭"
                  : "Close"
                : zh
                  ? "取消"
                  : "Cancel"}
            </button>
            {!created && !credential && (
              <button
                className="primary-button"
                disabled={
                  pending ||
                  !clusterID.trim() ||
                  (!!initialClusterID && !deployment)
                }
                onClick={() => void submit()}
              >
                {pending
                  ? zh
                    ? "处理中…"
                    : "Processing…"
                  : !initialClusterID
                    ? zh
                      ? "创建集群"
                      : "Create cluster"
                    : zh
                      ? "签发并生成部署文本"
                      : "Issue deployment text"}
              </button>
            )}
          </>
        }
      >
        <div className="section-heading">
          <div>
            <span className="eyebrow">
              <Shield size={13} />
              {zh ? "集群接入" : "Cluster access"}
            </span>
            <p>
              {zh
                ? "选择接入方式；创建、凭据签发和连接状态分别确认。"
                : "Choose an access mode. Creation, credential issuance and connectivity are confirmed separately."}
            </p>
          </div>
        </div>
        <section className="panel enrollment-create-panel">
          <form
            className="cert-form"
            onSubmit={(event) => {
              event.preventDefault();
              void submit();
            }}
          >
            <label>
              {zh ? "接入方式" : "Access mode"}
              <select
                value={mode}
                disabled={
                  !!initialClusterID || pending || !!created || !!credential
                }
                onChange={(event) => {
                  setMode(event.target.value as typeof mode);
                  setError("");
                  setFailure(undefined);
                }}
              >
                <option value="ClusterAgent">
                  {zh
                    ? "集群统一接入（Kubernetes）"
                    : "Cluster-wide access (Kubernetes)"}
                </option>
                <option value="NodeOnly">
                  {zh
                    ? "主机逐台接入（Docker / Raw）"
                    : "Per-host access (Docker / Raw)"}
                </option>
              </select>
            </label>
            <label>
              {zh ? "集群 ID" : "Cluster ID"}
              <input
                autoComplete="off"
                value={clusterID}
                onChange={(event) => {
                  setClusterID(event.target.value);
                  setError("");
                  setFailure(undefined);
                }}
                disabled={
                  !!initialClusterID || pending || !!created || !!credential
                }
                placeholder="lab-01"
                maxLength={57}
                required
              />
            </label>
            <p className="muted">
              {!initialClusterID
                ? zh
                  ? "仅创建空集群，不预建节点、不安装 Agent。创建后请在接入管理中添加凭据。"
                  : "Creates an empty cluster without Nodes or Agent installation. Add credentials in Access management afterwards."
                : mode === "NodeOnly"
                  ? zh
                    ? "创建空集群，不预建节点、不安装 Agent。Raw 仅支持管理；Docker 执行预览需在节点上另行启用。"
                    : "Creates an empty cluster without Nodes or Agent installation. Raw is management-only. Enable the Docker execution preview separately on the node."
                  : zh
                    ? "签发 Kubernetes Cluster Agent 身份并生成部署文本。签发成功不代表 Agent 已连接。"
                    : "Issues Kubernetes Cluster Agent credentials and deployment text. Issuance does not confirm Agent connectivity."}
            </p>
            {initialClusterID && configError && (
              <div role="alert" className="cert-error config-error-retry">
                <span>{configError}</span>
                <button
                  type="button"
                  className="secondary-button"
                  onClick={() => {
                    setConfigError("");
                    setConfigAttempt((attempt) => attempt + 1);
                  }}
                >
                  {zh ? "重试加载" : "Retry loading"}
                </button>
              </div>
            )}
            {error && (
              <div role="alert" className="cert-error">
                {error}
                <p>
                  {failure === "unconfirmed"
                    ? initialClusterID
                      ? zh
                        ? "签发结果不确定，可能已经发生。请先核实集群与凭据状态，再显式重新签发；不会自动重试。"
                        : "Signing result is unconfirmed and may have occurred. Verify the cluster and credential state before explicitly issuing again; no automatic retry."
                      : zh
                        ? "创建结果不确定，可能已成功。请先刷新集群列表核实；不会自动重试或接管已有集群。"
                        : "Creation result is unconfirmed and may have succeeded. Refresh the cluster list to verify before retrying; no automatic retry or adoption."
                    : failure === "conflict"
                      ? zh
                        ? "名称或范围已存在，或创建结果需核实。不会接管已有集群，请刷新集群列表核实后再操作。"
                        : "The name or scope may already exist or creation needs verification. Existing clusters are never adopted; refresh the cluster list before retrying."
                      : initialClusterID
                        ? zh
                          ? "本次请求未签发凭据。请修正后重试。"
                          : "This request did not issue a credential. Fix the input and retry."
                        : zh
                          ? "本次请求未创建集群。请修正后重试。"
                          : "This request did not create a cluster. Fix the input and retry."}
                </p>
              </div>
            )}
          </form>
          {created && (
            <div className="enrollment-created" role="status">
              <h3>
                {zh ? "集群已创建，暂无节点" : "Cluster created; no nodes yet"}
              </h3>
              <p>
                {created.name} · {created.id}
              </p>
              <button
                className="primary-button"
                onClick={() => onSelectCluster?.(created.id)}
              >
                {zh ? "查看集群" : "View cluster"}
              </button>
            </div>
          )}
          {credential && deployment && (
            <div className="enrollment-created">
              <h3>
                {zh
                  ? "已签发，尚未确认连接"
                  : "Issued; connection not confirmed"}
              </h3>
              <p className="muted">
                {zh
                  ? "文本包含私钥，请妥善保存后部署。"
                  : "This text contains a private key. Save it securely before deployment."}
              </p>
              <SensitiveText
                title={zh ? "部署配置 YAML" : "Deployment YAML"}
                text={buildDeployYaml(credential, deployment)}
                zh={zh}
              />
            </div>
          )}
        </section>
      </NodeEditorDialog>
      {confirmDialog}
    </>
  );
}
