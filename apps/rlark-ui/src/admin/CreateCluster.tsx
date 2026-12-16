import { useEffect, useState } from "react";
import {
  Check,
  ChevronRight,
  Copy,
  FileCode2,
  KeyRound,
  Server,
  Shield,
} from "lucide-react";
import type { Lang } from "../i18n";
import type { AgentCertListItem, SignAgentCertResponse } from "../types";
import {
  certificatesApi,
  systemConfigApi,
  type DeploymentConfig,
} from "../backend";
import { copyText } from "../utils/clipboard";
import { isValidAgentID } from "../utils/clusterManagement";
import { buildDeployYaml } from "../utils/deployYaml";
import { stringify } from "yaml";

export function CreateClusterPage({ lang }: { lang: Lang }) {
  const [clusterId, setClusterId] = useState("");
  const [managementMode, setManagementMode] = useState<
    "ClusterAgent" | "NodeOnly"
  >("ClusterAgent");
  const [nodeOnlyYaml, setNodeOnlyYaml] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<SignAgentCertResponse | null>(null);
  const [copied, setCopied] = useState(false);
  const [certList, setCertList] = useState<AgentCertListItem[]>([]);
  const [, setCertListLoading] = useState(true);
  const [expandedCluster, setExpandedCluster] = useState<string | null>(null);
  const [expandedResult, setExpandedResult] =
    useState<SignAgentCertResponse | null>(null);
  const [expandedCopied, setExpandedCopied] = useState(false);
  const [deploymentConfig, setDeploymentConfig] = useState<DeploymentConfig>(
    {},
  );

  const zh = lang === "zh";

  const fetchCertList = async () => {
    setCertListLoading(true);
    try {
      setCertList(await certificatesApi.list());
    } catch {
    } finally {
      setCertListLoading(false);
    }
  };

  useEffect(() => {
    fetchCertList();
    systemConfigApi
      .get({ refresh: true })
      .then((config) => {
        setDeploymentConfig(config.deployment || {});
      })
      .catch(() => {});
  }, []);

  const handleSign = async () => {
    const id = clusterId.trim();
    if (!id) return;
    if (!isValidAgentID(id)) {
      setError(
        zh
          ? "使用小写字母、数字和连字符，首尾为字母或数字，最长 57 个字符"
          : "Use lowercase letters, digits and hyphens, starting and ending with a letter or digit, at most 57 characters",
      );
      return;
    }
    setError("");
    if (managementMode === "NodeOnly") {
      setNodeOnlyYaml(
        stringify({
          apiVersion: "rlinf.io/v1alpha1",
          kind: "Cluster",
          metadata: {
            name: `rlark-${id}`,
            labels: { "rlark.io/tenant-id": "default" },
          },
          spec: { agentNamespace: `rlark-${id}`, managementMode: "NodeOnly" },
        }),
      );
      return;
    }
    setLoading(true);
    setError("");
    setResult(null);
    try {
      setResult(await certificatesApi.sign(id));
      fetchCertList();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  };

  const deployYaml = result ? buildDeployYaml(result, deploymentConfig) : "";

  const handleCopy = async () => {
    if (!(await copyText(deployYaml))) return;
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  const handleExpand = async (cid: string) => {
    if (expandedCluster === cid) {
      setExpandedCluster(null);
      setExpandedResult(null);
      return;
    }
    setExpandedCluster(cid);
    setExpandedResult(null);
    try {
      setExpandedResult(await certificatesApi.get(cid));
    } catch {}
  };

  const handleExpandedCopy = async () => {
    if (!expandedResult) return;
    const yaml = buildDeployYaml(expandedResult, deploymentConfig);
    if (!(await copyText(yaml))) return;
    setExpandedCopied(true);
    setTimeout(() => setExpandedCopied(false), 2000);
  };

  return (
    <div className="page-content resource-page create-cluster-page">
      <div className="section-heading create-cluster-heading">
        <div>
          <span className="eyebrow">
            <Shield size={13} />
            {zh ? "创建集群" : "Create Cluster"}
          </span>
          <h2>{zh ? "创建集群" : "Create Cluster"}</h2>
          <p>
            {zh
              ? "先选择管理形态。统一管理使用 Kubernetes Cluster Agent；分散节点可混合接入 Docker 和裸机，仅提供节点管理服务。"
              : "Choose a management mode. Unified management uses a Kubernetes Cluster Agent; independent nodes may mix Docker and Raw management services."}
          </p>
        </div>
      </div>

      <div className="cluster-enrollment-flow">
        <section className="cluster-enrollment-card">
          <div className="cluster-enrollment-card-head">
            <span className="cluster-enrollment-step">01</span>
            <div>
              <strong>
                {zh ? "命名并签发身份" : "Name and issue identity"}
              </strong>
              <small>
                {zh
                  ? "名称会成为集群在控制面中的唯一标识"
                  : "The name becomes the cluster identity in the control plane"}
              </small>
            </div>
          </div>
          <div className="cert-form">
            <label>
              <span>{zh ? "管理形态" : "Management mode"}</span>
              <select
                value={managementMode}
                onChange={(e) => {
                  setManagementMode(
                    e.target.value as "ClusterAgent" | "NodeOnly",
                  );
                  setResult(null);
                  setNodeOnlyYaml("");
                  setError("");
                }}
              >
                <option value="ClusterAgent">
                  {zh
                    ? "统一管理（Kubernetes Cluster Agent）"
                    : "Unified management (Kubernetes Cluster Agent)"}
                </option>
                <option value="NodeOnly">
                  {zh
                    ? "分散节点（Docker / 裸机）"
                    : "Independent nodes (Docker / Raw)"}
                </option>
              </select>
            </label>
            <label>
              <span>{zh ? "集群名称" : "Cluster Name"}</span>
              <input
                value={clusterId}
                onChange={(e) => setClusterId(e.target.value)}
                placeholder={
                  zh
                    ? "输入集群名称，例如 my-cluster-01"
                    : "Enter cluster name, e.g. my-cluster-01"
                }
                onKeyDown={(e) => e.key === "Enter" && handleSign()}
              />
            </label>
            <button
              className="primary-button"
              onClick={handleSign}
              disabled={loading || !clusterId.trim()}
            >
              {loading
                ? zh
                  ? "签发中..."
                  : "Signing..."
                : managementMode === "NodeOnly"
                  ? zh
                    ? "生成集群 YAML"
                    : "Generate Cluster YAML"
                  : zh
                    ? "签发证书"
                    : "Sign Certificate"}
            </button>
          </div>

          {error && <div className="cert-error">{error}</div>}
          <div className="cluster-enrollment-notes">
            <span>
              <KeyRound size={16} />
              {zh
                ? managementMode === "NodeOnly"
                  ? "每个节点独立签发 node-service 证书"
                  : "每个集群使用独立证书"
                : managementMode === "NodeOnly"
                  ? "Dedicated node-service certificate per node"
                  : "Dedicated certificate per cluster"}
            </span>
            <span>
              <Server size={16} />
              {zh
                ? managementMode === "NodeOnly"
                  ? "生成管理 API 的 Cluster 配置，不安装 Agent"
                  : "生成 Kubernetes Agent 部署配置"
                : managementMode === "NodeOnly"
                  ? "Generates management API Cluster configuration; does not install Agents"
                  : "Generates Kubernetes Agent deployment"}
            </span>
          </div>
        </section>

        {nodeOnlyYaml && (
          <section className="cert-result cluster-enrollment-result">
            <h3>
              {zh
                ? "分散节点集群配置（尚未创建）"
                : "Independent-node configuration (not created yet)"}
            </h3>
            <p>
              {zh
                ? "在管理 API 上应用此 YAML。示例租户为 default；其他租户需修改标签并签发匹配租户的证书。每个节点使用同一集群 ID，独立节点 ID 与证书。首次认证接入也可自动创建 NodeOnly 集群；不会修改已有集群形态。"
                : "Apply this YAML to the management API. The example tenant is default; for other tenants change the label and issue matching credentials. Each node uses the same Cluster ID with its own Node ID and credential. First authenticated contact can also create a NodeOnly cluster; existing modes are never changed automatically."}
            </p>
            <pre>{nodeOnlyYaml}</pre>
            <p>
              {zh
                ? "请参阅管理指南：Docker / Raw 节点服务接入。此模式不提供任务执行或统一部署 YAML。"
                : "See the Docker / Raw node service access admin guide. This mode does not provide workload execution or unified deployment YAML."}
            </p>
          </section>
        )}

        {result && (
          <section className="cert-result cluster-enrollment-result">
            <div className="cert-result-header">
              <div>
                <Check size={18} />
                <strong>
                  {zh ? "证书签发成功" : "Certificate signed successfully"}
                </strong>
              </div>
              <small>
                {zh ? "集群" : "Cluster"}: {result.cluster_id} ·{" "}
                {zh ? "服务器" : "Server"}: {result.server_addr}
              </small>
            </div>
            <div className="cert-yaml-block cluster-yaml-card">
              <div className="cert-yaml-head">
                <div>
                  <FileCode2 size={16} />
                  <strong>{zh ? "部署配置 YAML" : "Deployment YAML"}</strong>
                </div>
                <button className="secondary-button" onClick={handleCopy}>
                  <Copy size={14} />
                  {copied ? (zh ? "已复制" : "Copied") : zh ? "复制" : "Copy"}
                </button>
              </div>
              <pre>{deployYaml}</pre>
            </div>
          </section>
        )}
      </div>

      {certList.length > 0 && (
        <section className="signed-clusters-panel">
          <div className="signed-clusters-heading">
            <div>
              <span className="eyebrow">
                <Shield size={13} />
                {zh ? "已签发集群" : "Signed Clusters"}
              </span>
              <h3>{zh ? "已签发集群" : "Signed Clusters"}</h3>
              <p>
                {zh
                  ? "展开集群可重新获取按当前默认值生成的部署 YAML。"
                  : "Expand a cluster to regenerate deployment YAML with current defaults."}
              </p>
            </div>
            <span>{certList.length}</span>
          </div>
          <div className="cert-list">
            {certList.map((item) => (
              <div key={item.cluster_id} className="cert-list-item">
                <div
                  className={
                    "cert-list-row" +
                    (expandedCluster === item.cluster_id ? " expanded" : "")
                  }
                  onClick={() => handleExpand(item.cluster_id)}
                >
                  <span className="cert-list-icon">
                    <Server size={15} />
                  </span>
                  <span className="cert-list-name">{item.cluster_id}</span>
                  <small className="cert-list-date">
                    {new Date(item.created_at).toLocaleString(
                      zh ? "zh-CN" : "en-US",
                    )}
                  </small>
                  <ChevronRight
                    size={16}
                    className={
                      "cert-list-chevron" +
                      (expandedCluster === item.cluster_id ? " rotated" : "")
                    }
                  />
                </div>
                {expandedCluster === item.cluster_id && (
                  <div className="signed-cluster-detail">
                    {expandedResult ? (
                      <div className="cert-yaml-block cluster-yaml-card signed-cluster-yaml">
                        <div className="cert-yaml-head">
                          <div>
                            <FileCode2 size={16} />
                            <strong>
                              {zh ? "部署配置 YAML" : "Deployment YAML"}
                            </strong>
                          </div>
                          <button
                            className="secondary-button"
                            onClick={(event) => {
                              event.stopPropagation();
                              handleExpandedCopy();
                            }}
                          >
                            <Copy size={14} />
                            {expandedCopied
                              ? zh
                                ? "已复制"
                                : "Copied"
                              : zh
                                ? "复制"
                                : "Copy"}
                          </button>
                        </div>
                        <pre>
                          {buildDeployYaml(expandedResult, deploymentConfig)}
                        </pre>
                      </div>
                    ) : (
                      <div className="signed-cluster-loading">
                        <span />
                        {zh
                          ? "正在获取证书与部署配置..."
                          : "Loading certificate and deployment configuration..."}
                      </div>
                    )}
                  </div>
                )}
              </div>
            ))}
          </div>
        </section>
      )}
    </div>
  );
}
