import { useState } from "react";
import { Activity, Link2, MonitorCheck, RefreshCw, Server } from "lucide-react";
import type { ClusterSummary, CRDNode, SignAgentCertResponse } from "../types";
import {
  certificatesApi,
  systemConfigApi,
  type NodeServiceCertificate,
  type DeploymentConfig,
} from "../backend";
import { signingFailureOutcome, type SigningFailureOutcome } from "../api";
import { buildDeployYaml } from "../utils/deployYaml";
import {
  nodeServiceRequest,
  resolveClusterClientID,
} from "../utils/enrollment";
import { clusterAccessLabel } from "../utils/clusterManagement";
import { SensitiveText } from "./SensitiveText";
import { ClusterCredentialTable } from "./ClusterCredentialTable";
import { CreateClusterPage } from "../admin/CreateCluster";
import { NodeEditorDialog } from "./NodeEditorDialog";
import { DockerNodeDeployment } from "./DockerNodeDeployment";
import { useConfirm } from "./ConfirmDialog";

const shellQuote = (value: string) =>
  "'" + value.replaceAll("'", "'\\''") + "'";

export function ClusterAccess({
  cluster,
  nodes,
  zh,
  onRefresh,
  refreshing,
}: {
  cluster: ClusterSummary;
  nodes: CRDNode[];
  zh: boolean;
  onRefresh: () => void;
  refreshing: boolean;
}) {
  const { confirm: ask, confirmDialog } = useConfirm(zh);
  const clientID = resolveClusterClientID(cluster);
  const [open, setOpen] = useState(false);
  const [agentDelivery, setAgentDelivery] = useState<{
    credential: SignAgentCertResponse;
    deployment: DeploymentConfig;
  }>();
  const [agentPending, setAgentPending] = useState(false);
  const [agentError, setAgentError] = useState("");
  const retrieveAgent = async (item: import("../backend").AccessCredential) => {
    setAgentError("");
    if (!clientID) {
      setAgentError(
        zh
          ? "集群逻辑身份缺失或存在范围冲突，请刷新并核实后再读取部署材料。"
          : "Cluster logical identity is missing or ambiguous. Refresh and verify before reading deployment material.",
      );
      return;
    }
    setAgentPending(true);
    try {
      const [credential, config] = await Promise.all([
        certificatesApi.get(clientID, item),
        systemConfigApi.get({ refresh: true }),
      ]);
      setAgentDelivery({ credential, deployment: config.deployment || {} });
    } catch (e) {
      setAgentError(e instanceof Error ? e.message : String(e));
    } finally {
      setAgentPending(false);
    }
  };
  const closeAgentDelivery = async () => {
    if (
      await ask({
        message: zh
          ? "关闭部署材料？请确认已保存。"
          : "Close deployment material? Confirm it is saved.",
        confirmLabel: zh ? "关闭并放弃" : "Close and discard",
        danger: true,
      })
    )
      setAgentDelivery(undefined);
  };
  const nodeOnly = cluster.managementMode === "NodeOnly";
  const identityIncomplete =
    !clientID ||
    cluster.agentNamespaceConflict ||
    (nodeOnly && (!cluster.uid || !cluster.tenantId));
  return (
    <section className="cluster-access">
      <div className="cluster-access-strip node-access-panel">
        <div className="cluster-access-head">
          <div>
            <span className="eyebrow">
              {zh ? "接入概览" : "Access overview"}
            </span>
            <strong>{zh ? "节点接入状态" : "Node access status"}</strong>
          </div>
          <button
            className="secondary-button"
            onClick={onRefresh}
            disabled={refreshing}
          >
            <RefreshCw
              size={15}
              className={refreshing ? "job-action-loading" : ""}
            />
            {zh ? "刷新状态" : "Refresh status"}
          </button>
        </div>
        <dl className="cluster-access-summary">
          <div>
            <dt>
              <Link2 size={15} />
              {zh ? "接入方式" : "Access mode"}
            </dt>
            <dd>
              {nodeOnly
                ? zh
                  ? "主机逐台接入"
                  : "Per-host access"
                : zh
                  ? "集群统一接入"
                  : "Cluster-wide access"}
            </dd>
          </div>
          <div>
            <dt>
              <Activity size={15} />
              {zh ? "接入状态" : "Access status"}
            </dt>
            <dd>{clusterAccessLabel(cluster, zh)}</dd>
          </div>
          <div>
            <dt>
              <MonitorCheck size={15} />
              {zh ? "已连接节点" : "Connected nodes"}
            </dt>
            <dd>
              {cluster.connectedNodes ?? "—"} / {cluster.totalNodes}
            </dd>
          </div>
          <div>
            <dt>
              <Server size={15} />
              {zh ? "已登记节点" : "Registered nodes"}
            </dt>
            <dd>{nodes.length}</dd>
          </div>
        </dl>
        <div className="cluster-access-notes">
          {nodeOnly ? (
            <p className="cluster-access-note">
              {zh
                ? "节点首次认证连接后出现在节点资源中。签发不创建节点，也不证明连接成功；重新签发不会吊销旧凭据。"
                : "Nodes appear in Node resources after first authenticated contact. Issuance neither creates a Node nor proves connectivity; reissuance does not revoke older credentials."}
            </p>
          ) : (
            <p className="cluster-access-note">
              {zh
                ? "此集群统一接入节点。可在下方管理集群部署材料，无需逐台配置。"
                : "Nodes join as a group. Manage deployment material below without configuring individual hosts."}
            </p>
          )}
          {identityIncomplete && (
            <p role="alert" className="cert-error">
              {zh
                ? "集群身份不完整或范围冲突，请刷新并核实后再签发或读取材料。"
                : "Cluster identity is incomplete or ambiguous. Refresh and verify before signing or reading material."}
            </p>
          )}
          {agentError && (
            <p role="alert" className="cert-error">
              {agentError}
            </p>
          )}
        </div>
      </div>
      <ClusterCredentialTable
        key={`${cluster.uid}:${cluster.tenantId}:${clientID}`}
        issuing={open}
        cluster={cluster}
        zh={zh}
        pending={agentPending}
        onIssue={() => setOpen(true)}
        onView={(item) => void retrieveAgent(item)}
      />
      {agentDelivery && (
        <NodeEditorDialog
          title={zh ? "现有集群部署材料" : "Stored cluster deployment material"}
          closeLabel={zh ? "关闭" : "Close"}
          pending={false}
          dirty
          onClose={() => void closeAgentDelivery()}
          actions={
            <button
              className="secondary-button"
              onClick={() => void closeAgentDelivery()}
            >
              {zh ? "关闭" : "Close"}
            </button>
          }
        >
          <SensitiveText
            title={
              zh
                ? "Kubernetes 部署 YAML（现有集群凭据）"
                : "Kubernetes deployment YAML (existing cluster credential)"
            }
            text={buildDeployYaml(
              agentDelivery.credential,
              agentDelivery.deployment,
            )}
            zh={zh}
          />
        </NodeEditorDialog>
      )}
      {open && nodeOnly && clientID && (
        <NodeCredentialDialog
          cluster={cluster}
          zh={zh}
          onClose={() => setOpen(false)}
        />
      )}
      {open && !nodeOnly && clientID && (
        <CreateClusterPage
          lang={zh ? "zh" : "en"}
          initialClusterID={clientID}
          scope={cluster}
          onClose={() => setOpen(false)}
        />
      )}
      {confirmDialog}
    </section>
  );
}

function NodeCredentialDialog({
  cluster,
  zh,
  onClose,
}: {
  cluster: ClusterSummary;
  zh: boolean;
  onClose: () => void;
}) {
  const { confirm: ask, confirmDialog } = useConfirm(zh);
  const [nodeID, setNodeID] = useState("");
  const [runtime, setRuntime] = useState<"Docker" | "Raw">("Docker");
  const [pending, setPending] = useState(false);
  const [result, setResult] = useState<NodeServiceCertificate>();
  const [error, setError] = useState("");
  const [outcome, setOutcome] = useState<SigningFailureOutcome>();
  const [uncertain, setUncertain] = useState(false);
  const [acknowledged, setAcknowledged] = useState(false);
  const close = async () => {
    if (pending) return;
    const message =
      result && uncertain
        ? zh
          ? "本次已交付的私钥关闭后无法取回，且最近一次签发结果不确定。确认已保存并关闭？"
          : "A delivered private key cannot be retrieved after closing, and the latest signing result was unconfirmed. Confirm it is saved and close?"
        : result
          ? zh
            ? "关闭后无法再次取回本次私钥，确认已妥善保存？"
            : "This private key cannot be retrieved after closing. Have you saved it securely?"
          : zh
            ? "最近一次签发结果不确定。关闭将丢失该警告，确认关闭？"
            : "The latest signing result is unconfirmed. Closing discards this warning. Close anyway?";
    if (
      (result || uncertain) &&
      !(await ask({
        message,
        confirmLabel: zh ? "关闭并放弃" : "Close and discard",
        danger: true,
      }))
    )
      return;
    onClose();
  };
  const sign = async () => {
    if (pending || !acknowledged) return;
    setError("");
    let request;
    try {
      request = nodeServiceRequest(cluster, nodeID, runtime);
    } catch (e) {
      setOutcome("failed");
      setError(e instanceof Error ? e.message : String(e));
      return;
    }
    setPending(true);
    try {
      setResult(await certificatesApi.signNodeService(request));
      setOutcome(undefined);
      setUncertain(false);
    } catch (e) {
      const nextOutcome = signingFailureOutcome(e);
      setOutcome(nextOutcome);
      setError(e instanceof Error ? e.message : String(e));
      if (nextOutcome === "unconfirmed") {
        setUncertain(true);
        setAcknowledged(false);
      }
    } finally {
      setPending(false);
    }
  };
  return (
    <>
      <NodeEditorDialog
        title={zh ? "节点接入凭据" : "Node access credential"}
        closeLabel={zh ? "关闭" : "Close"}
        pending={pending}
        dirty={pending || !!result || uncertain}
        onClose={() => void close()}
        actions={
          <>
            <button
              className="secondary-button"
              onClick={() => void close()}
              disabled={pending}
            >
              {zh ? "关闭" : "Close"}
            </button>
            {!result && (
              <button
                className="primary-button"
                onClick={() => void sign()}
                disabled={pending || !nodeID || !acknowledged}
              >
                {pending
                  ? zh
                    ? "签发中…"
                    : "Issuing…"
                  : zh
                    ? "签发凭据"
                    : "Issue credential"}
              </button>
            )}
          </>
        }
      >
        <p>
          {cluster.name} · {resolveClusterClientID(cluster) ?? cluster.id}
        </p>
        {!result ? (
          <div className="cert-form">
            <label>
              {zh
                ? "稳定 Node ID（不是主机名或 IP）"
                : "Stable Node ID (not hostname or IP)"}
              <input
                autoComplete="off"
                value={nodeID}
                onChange={(event) => setNodeID(event.target.value)}
                disabled={pending}
                maxLength={253}
              />
            </label>
            <label>
              {zh ? "运行时" : "Runtime"}
              <select
                value={runtime}
                onChange={(event) =>
                  setRuntime(event.target.value as "Docker" | "Raw")
                }
                disabled={pending}
              >
                <option>Docker</option>
                <option>Raw</option>
              </select>
            </label>
            <p className="muted">
              {runtime === "Docker"
                ? zh
                  ? "默认仅管理 Linux 节点。UniversalPod 执行预览需在 Docker 节点上另行启用。"
                  : "Linux node management is the default. Enable the UniversalPod execution preview separately on the Docker node."
                : zh
                  ? "Raw 仅支持 Linux 节点管理。"
                  : "Raw supports Linux node management only."}{" "}
              {zh
                ? "不支持远程安装。私钥仅交付一次。签发结果不确定时不要自动重试。"
                : "No remote installation. Private keys are delivered once. Do not retry automatically after an uncertain result."}
            </p>
            <label className="enrollment-ack">
              <input
                type="checkbox"
                checked={acknowledged}
                disabled={pending}
                onChange={(event) => setAcknowledged(event.target.checked)}
              />
              {uncertain
                ? zh
                  ? "我已核实集群与节点身份，确认主动进行另一次签发（不会自动重试）"
                  : "I verified cluster and node identity and choose to issue again explicitly (no automatic retry)"
                : zh
                  ? "我会妥善保存私钥；重新签发不会吊销旧凭据"
                  : "I will keep the key secure; reissuance does not revoke older credentials"}
            </label>
            {error && (
              <div role="alert" className="cert-error">
                {error}
                <p>
                  {outcome === "rejected"
                    ? zh
                      ? "Server 明确拒绝，未签发。请修正输入或身份问题后重试。"
                      : "The server explicitly rejected signing; no credential was issued. Fix the input or identity and retry."
                    : outcome === "unconfirmed"
                      ? zh
                        ? "签发结果不确定，可能已签发。不会自动重试；核实集群与节点身份，并重新勾选确认后才能主动再次签发。"
                        : "The signing result is unconfirmed and may already have issued a credential. Nothing is retried automatically; verify cluster and node identity and acknowledge again before explicitly issuing."
                      : zh
                        ? "本次请求未签发凭据。请检查错误后重试。"
                        : "This request did not issue a credential. Inspect the error and retry."}
                </p>
              </div>
            )}
          </div>
        ) : (
          <>
            <p role="status">
              {zh
                ? "已签发，尚未确认节点连接"
                : "Issued; node connection is not confirmed"}{" "}
              · {result.node_id} · {result.runtime}
            </p>
            <p>
              {result.runtime === "Docker"
                ? zh
                  ? "将以下文本分别保存到受保护文件；Docker 样例使用 Docker Compose 的容器重启策略。关闭后不可重取私钥。"
                  : "Save these texts as protected files; the Docker sample uses a Docker Compose restart policy. The private key cannot be retrieved after closing."
                : zh
                  ? "将以下文本分别保存到受保护文件，仅供外部监督运行的 Agent 使用。关闭后不可重取私钥。"
                  : "Save these texts as protected files for an externally supervised Agent. The private key cannot be retrieved after closing."}
            </p>
            <SensitiveText title="ca.crt" text={result.ca_cert} zh={zh} />
            <SensitiveText title="node.crt" text={result.node_cert} zh={zh} />
            <SensitiveText title="node.key" text={result.node_key} zh={zh} />
            <p>
              {zh ? "服务地址" : "Server address"}: {result.server_addr}
            </p>
            {result.runtime === "Docker" ? (
              <DockerNodeDeployment credential={result} zh={zh} />
            ) : (
              <pre className="enrollment-command">{`agent --mode=node --agent-type=${result.runtime.toLowerCase()} \\\n  --server-address=${shellQuote(result.server_addr)} \\\n  --ca-cert=/etc/rlark/ca.crt \\\n  --client-cert=/etc/rlark/node.crt --client-key=/etc/rlark/node.key \\\n  --node-state-dir=/var/lib/rlark/agent`}</pre>
            )}
          </>
        )}
      </NodeEditorDialog>
      {confirmDialog}
    </>
  );
}
