import { useEffect, useMemo, useRef, useState } from "react";
import { logger } from "../logger";

import {
  deviceRequestError,
  deviceResourceOptions,
  applyDevicePlacement,
  placementDevice,
} from "../utils/taskDevices";

type ImageUsage = {
  image: string;
  useCount: number;
  lastUsedAt: string;
};

function parseQuantityMi(size: string): string {
  const match = size.match(/^(\d+)(Mi|Gi)$/);
  if (!match) return "";
  const num = Number(match[1]);
  if (match[2] === "Gi") return String(num * 1024);
  return String(num);
}

function parseMemoryToMi(mem: string): number {
  const match = mem.match(/^(\d+)(Mi|Gi|Ki|Ti)$/);
  if (!match) return 0;
  const num = Number(match[1]);
  switch (match[2]) {
    case "Ti":
      return num * 1024 * 1024;
    case "Gi":
      return num * 1024;
    case "Mi":
      return num;
    case "Ki":
      return Math.floor(num / 1024);
    default:
      return 0;
  }
}

function formatMi(mi: number): string {
  if (mi >= 1024) {
    return `${Math.floor(mi / 1024)}Gi`;
  }
  return `${mi}Mi`;
}

function formatImageUsage(usedAt: string, useCount: number, zh: boolean) {
  const seconds = Math.max(
    0,
    Math.floor((Date.now() - Date.parse(usedAt)) / 1000),
  );
  const relative =
    seconds < 60
      ? zh
        ? "刚刚"
        : "just now"
      : seconds < 3600
        ? zh
          ? `${Math.floor(seconds / 60)} 分钟前`
          : `${Math.floor(seconds / 60)}m ago`
        : seconds < 86400
          ? zh
            ? `${Math.floor(seconds / 3600)} 小时前`
            : `${Math.floor(seconds / 3600)}h ago`
          : zh
            ? `${Math.floor(seconds / 86400)} 天前`
            : `${Math.floor(seconds / 86400)}d ago`;
  return zh
    ? `${relative}使用 · ${useCount} 次`
    : `${relative} · used ${useCount} times`;
}
import { Check, ChevronDown, Info, Plus, Trash2, X } from "lucide-react";
import {
  storageClasses as mockStorageClasses,
  type Cluster,
  clusters,
  type Job,
  type JobType,
  type PlacementMode,
} from "../data";
import type { Copy } from "../i18n";
import type { RoleResource } from "../types";
import type { JobTag } from "../data";
import {
  ROLE_TEMPLATES,
  applyDefaultClusters,
  clusterNodeNamespaces,
  generateJobCRD,
  generateJobResourceName,
  isClusterSchedulable,
  isSchedulableClusterValue,
  isValidJobDisplayName,
  isValidRoleName,
  JOB_DISPLAY_NAME_MAX_LENGTH,
  matchNodeSelector,
  ROLE_NAME_MAX_LENGTH,
  parseNodeSelectorStr,
  recoverSourceClusters,
  schedulableNodeNamespaces,
  selectorToStr,
} from "../utils/job";
import { toYaml } from "../utils/yaml";
import { describeVolumeSource } from "../utils/crd";
import { useNodeLabels } from "../utils/nodes";
import { nodeAvailabilityState } from "../utils/nodeState";
import { imageReferenceHasWhitespace } from "../utils/imageReference";
import { RoleNameInput } from "../components/create";
import { CodeEditorField } from "../components/CodeEditor";
import { TagEditor } from "../components/TagEditor";
import { ResourcePlacementPicker } from "../components/ResourcePlacementPicker";
import {
  availableResource,
  reclaimableResourcesForTasks,
  type ReclaimableResources,
} from "../utils/resourceAvailability";
import {
  initialJobSSHKeys,
  partitionSelectableSSHPublicKeys,
  keyMaterial,
  splitSSHPublicKeys,
  type SSHUserKey,
} from "../utils/sshKeys";

// 一个集群选择值可能是 id、name 或 Agent 命名空间，三者都指向同一个集群。
function clusterMatchesValue(cluster: Cluster, value: string): boolean {
  return (
    cluster.id === value ||
    cluster.name === value ||
    cluster.agentNamespace === value
  );
}

// 新建任务的角色使用默认集群，需要跟随集群列表归一；复制/编辑任务的集群是
// 用户此前的显式选择，只能在确认失效时原样保留并提示，否则界面看起来像数据
// 被静默改写。返回 null 表示无需改动。
function resolveRoleCluster(
  roleKey: string,
  resource: RoleResource,
  clusters: Cluster[],
  sourceRoleIds: Set<string>,
): RoleResource | null {
  const match = clusters.find((cluster) =>
    clusterMatchesValue(cluster, resource.cluster),
  );
  if (match) {
    return match.id === resource.cluster
      ? null
      : { ...resource, cluster: match.id };
  }
  if (sourceRoleIds.has(roleKey)) return null;
  return { ...resource, cluster: clusters[0].id };
}

function ClusterSelect({
  clusters,
  value,
  zh,
  onChange,
}: {
  clusters: Cluster[];
  value: string;
  zh: boolean;
  onChange: (value: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const selected = clusters.find((cluster) =>
    clusterMatchesValue(cluster, value),
  );

  useEffect(() => {
    const closeOnOutsideClick = (event: MouseEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", closeOnOutsideClick);
    return () => document.removeEventListener("mousedown", closeOnOutsideClick);
  }, []);

  const typeLabel = (cluster: Cluster) =>
    cluster.type === "Embodied"
      ? zh
        ? "具身设备集群"
        : "Embodied"
      : zh
        ? "云算力集群"
        : "Cloud compute";
  const statusLabel = (cluster: Cluster) => {
    const labels: Record<string, { zh: string; en: string }> = {
      Online: { zh: "运行正常", en: "Online" },
      Offline: { zh: "离线", en: "Offline" },
      Downgraded: { zh: "服务降级", en: "Downgraded" },
      Cordoned: { zh: "停用调度", en: "Cordoned" },
      Draining: { zh: "排空中", en: "Draining" },
      Delisted: { zh: "已下架", en: "Delisted" },
    };
    const label = labels[cluster.phase] ?? {
      zh: cluster.phase,
      en: cluster.phase,
    };
    return zh ? label.zh : label.en;
  };

  const optionContent = (cluster: Cluster) => (
    <>
      <strong>{cluster.name}</strong>
      <span className="worker-cluster-type">{typeLabel(cluster)}</span>
      <span className={`worker-cluster-state ${cluster.phase.toLowerCase()}`}>
        <i aria-hidden="true" />
        {statusLabel(cluster)}
      </span>
    </>
  );

  return (
    <div
      className="worker-cluster-select"
      ref={rootRef}
      onKeyDown={(event) => {
        if (event.key === "Escape" && open) {
          event.stopPropagation();
          setOpen(false);
        }
      }}
    >
      <button
        type="button"
        className="worker-cluster-trigger"
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => setOpen((current) => !current)}
      >
        {selected ? (
          optionContent(selected)
        ) : (
          <span className="worker-cluster-placeholder">
            {zh ? "请选择集群" : "Select a cluster"}
          </span>
        )}
        <ChevronDown size={15} className={open ? "open" : undefined} />
      </button>
      {open && (
        <div className="worker-cluster-options" role="listbox">
          {clusters.map((cluster) => {
            const active = clusterMatchesValue(cluster, value);
            return (
              <button
                type="button"
                role="option"
                aria-selected={active}
                className={active ? "active" : undefined}
                key={cluster.id}
                onClick={() => {
                  onChange(cluster.id);
                  setOpen(false);
                }}
              >
                {optionContent(cluster)}
                {active && <Check size={15} className="worker-cluster-check" />}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

// 角色以 id 作为唯一标识，name 为显示名称（允许留空），
// 避免多个未命名角色共用同一标识导致编辑联动。
type RoleEntry = { id: string; name: string };
let roleSeq = 0;

export function CreateJobModal({
  onClose,
  onSuccess,
  copy: c,
  cloneJob,
  editJob,
  restartAfterSave = false,
}: {
  onClose: () => void;
  onSuccess: (message: string, jobName: string) => void;
  copy: Copy;
  cloneJob?: Job | null;
  editJob?: Job | null;
  restartAfterSave?: boolean;
}) {
  const zh = c.nav.overview === "总览";
  const isEdit = !!editJob;
  const sourceJob = editJob ?? cloneJob;
  const [type, setType] = useState<JobType>(sourceJob?.type ?? "RL");
  const [step, setStep] = useState(1);
  const [submitting, setSubmitting] = useState(false);
  const [editTarget, setEditTarget] = useState<JobEditTarget | null>(
    editJob ?? null,
  );
  const [editRecovery, setEditRecovery] = useState<{
    refreshing?: boolean;
    candidate?: JobEditTarget;
    message?: string;
  } | null>(null);
  const [error, setError] = useState("");
  const [errorNonce, setErrorNonce] = useState(0);
  const errorBannerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (error && errorBannerRef.current) {
      errorBannerRef.current.scrollIntoView({
        behavior: "smooth",
        block: "center",
      });
    }
  }, [error, errorNonce]);

  useEffect(() => {
    const handleEscape = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !submitting) onClose();
    };
    document.addEventListener("keydown", handleEscape);
    return () => document.removeEventListener("keydown", handleEscape);
  }, [onClose, submitting]);

  const [roles, setRoles] = useState<RoleEntry[]>(() =>
    (sourceJob?.defaultRoles ?? ROLE_TEMPLATES[type]).map((name) => ({
      id: name,
      name,
    })),
  );
  const [jobName, setJobName] = useState(
    sourceJob
      ? editJob
        ? sourceJob.displayName
        : sourceJob.displayName + "-copy"
      : "",
  );
  const [jobResourceName] = useState(() =>
    editJob ? editJob.name : generateJobResourceName(),
  );
  const [headerRole, setHeaderRole] = useState(
    sourceJob?.headerRole ?? roles[0]?.id ?? "",
  );
  const selectedHeader = roles.some((entry) => entry.id === headerRole)
    ? headerRole
    : (roles[0]?.id ?? "");
  const jobNameInvalid =
    jobName.trim().length > 0 && !isValidJobDisplayName(jobName.trim());

  const [runtimeMode, setRuntimeMode] = useState<"persistent" | "ephemeral">(
    sourceJob?.runtimeMode === "ephemeral" ? "ephemeral" : "persistent",
  );
  const [runScript, setRunScript] = useState(
    sourceJob?.command ??
      "python train.py --config /mnt/config/train.yaml --dataset /mnt/dataset --output /mnt/checkpoints",
  );
  const [tensorBoardDir, setTensorBoardDir] = useState(
    sourceJob?.tensorBoardDir ?? "",
  );
  // Never seed a new draft or its YAML from an unverified snapshot.
  const [sshPublicKeys, setSSHPublicKeys] = useState(() =>
    splitSSHPublicKeys(editJob?.sshPublicKey),
  );
  const [tags, setTags] = useState<JobTag[]>(sourceJob?.tags ?? []);
  const [allJobTags, setAllJobTags] = useState<
    Array<{ key: string; values: string[] }>
  >([]);
  const [sshKeys, setSShKeys] = useState<SSHUserKey[]>([]);
  const [sshEnabled, setSSHEnabled] = useState(() =>
    Boolean(editJob?.sshPublicKey?.trim()),
  );
  const initializedSSH = useRef(false);
  const [sshKeysLoaded, setSShKeysLoaded] = useState(false);
  const [keyTenantID, setKeyTenantID] = useState("");
  const [sshDirectoryError, setSSHDirectoryError] = useState("");
  const [sshDirectoryRetry, setSSHDirectoryRetry] = useState(0);
  const sshPublicKey = isEdit || sshKeysLoaded ? sshPublicKeys.join("\n") : "";
  const cloneKeys = cloneJob ? (cloneJob.sshPublicKey ?? "") : undefined;
  const sourceTenant = sourceJob?.tenantID;
  const [reclaimableResources, setReclaimableResources] =
    useState<ReclaimableResources>({});
  const { nodes: allNodes, loading: nodesLoading } = useNodeLabels();
  const [availableClusters, setAvailableClusters] = useState<Cluster[]>(
    clusters.slice(0, 4),
  );
  // Node CR 仅从当前可调度的集群中选取。已停止调度或已删除的集群仍可能残留
  // Node，若把它们的节点作为候选，复制/编辑后的任务会创建成功却无法被调度。
  const [placementNamespaces, setPlacementNamespaces] = useState<Set<string>>(
    new Set(),
  );
  const defaultCluster = availableClusters[0]?.id ?? "";
  const placementNodes = useMemo(
    () =>
      allNodes.filter((node) =>
        placementNamespaces.has(node.metadata.namespace ?? ""),
      ),
    [allNodes, placementNamespaces],
  );
  const [storageClasses, setStorageClasses] = useState<
    { id: string; name: string; description: string; bucket: string }[]
  >([]);
  const [storageClassLoading, setStorageClassLoading] = useState(false);
  const [storageClassFetched, setStorageClassFetched] = useState(false);
  const [clustersLoaded, setClustersLoaded] = useState(false);
  const [recentImages, setRecentImages] = useState<ImageUsage[]>([]);
  const [imagePickerRole, setImagePickerRole] = useState<string | null>(null);
  const lastFetchedStorageClusterRef = useRef<string>("");
  // 复制/编辑任务时，角色上记录的集群是用户此前的显式选择。它可能已停止调度，
  // 但只有在确认失效后才允许提示重新选择，不能静默换成列表首项。
  const sourceRoleIdsRef = useRef(
    new Set((sourceJob?.resources ?? []).map((res) => res.role)),
  );
  // 新任务不需要从源任务恢复集群，直接进入可补默认值的状态。
  const [recoveryDone, setRecoveryDone] = useState(
    () => sourceRoleIdsRef.current.size === 0,
  );
  const fetchRecentImages = () => {
    imagesApi
      .list<ImageUsage>()
      .then(setRecentImages)
      .catch(() => {});
  };

  useEffect(() => {
    jobsApi
      .listTags()
      .then(setAllJobTags)
      .catch(() => {});
  }, []);

  const editUid = editTarget?.uid;
  useEffect(() => {
    if (!editUid || !restartAfterSave) return;
    let current = true;
    setReclaimableResources({});
    tasksApi
      // Tasks carry their Job name only as a digest label, so select by the
      // Job UID label.
      .list({ labelSelector: `rlinf.io/job-uid=${editUid}` })
      .then((items) => {
        if (current)
          setReclaimableResources(reclaimableResourcesForTasks(items));
      })
      .catch(() => {});
    return () => {
      current = false;
    };
  }, [editUid, restartAfterSave]);

  useEffect(() => {
    let pending: AbortController | undefined;
    const refresh = () => {
      pending?.abort();
      const controller = new AbortController();
      pending = controller;
      setSShKeysLoaded(false);
      setSShKeys([]);
      sshKeysApi
        .directory(controller.signal, sourceTenant)
        .then(({ tenantID, keys }) => {
          if (controller.signal.aborted) return;
          setKeyTenantID(tenantID);
          setSShKeys(keys);
          if (!isEdit) {
            if (!initializedSSH.current && cloneKeys !== undefined) {
              const selected = initialJobSSHKeys(keys, cloneKeys);
              setSSHPublicKeys(selected);
              setSSHEnabled(selected.length > 0);
            } else {
              setSSHPublicKeys(
                (current) =>
                  partitionSelectableSSHPublicKeys(current, keys).known,
              );
            }
          }
          initializedSSH.current = true;
          setSShKeysLoaded(true);
          setSSHDirectoryError("");
        })
        .catch((err: unknown) => {
          if (!controller.signal.aborted) setSSHDirectoryError(String(err));
        });
    };
    refresh();
    window.addEventListener("focus", refresh);
    return () => {
      pending?.abort();
      window.removeEventListener("focus", refresh);
    };
  }, [sourceTenant, cloneKeys, isEdit, sshDirectoryRetry]);

  // A draft (including its injected key values and source Job) belongs to the
  // tenant where it was opened. Close it when the console changes workspace.
  useEffect(() => {
    window.addEventListener("rlark:tenant-changed", onClose);
    return () => window.removeEventListener("rlark:tenant-changed", onClose);
  }, [onClose]);

  useEffect(() => {
    clustersApi
      .list<Partial<Cluster> & { agentNamespace?: string }>()
      .then((data) => {
        const list: Array<Cluster & { agentNamespace?: string }> = data.map(
          (c) => ({
            id: c.id ?? c.name ?? "",
            name: c.name ?? c.id ?? "",
            type: c.type === "Embodied" ? "Embodied" : "Cloud",
            region: c.region ?? "",
            location: c.location ?? "",
            phase: c.phase ?? "Online",
            cloudNodes: c.cloudNodes ?? 0,
            embodiedNodes: c.embodiedNodes ?? 0,
            robots: c.robots ?? 0,
            gpuModels: c.gpuModels ?? [],
            robotModels: c.robotModels ?? [],
            cpuUsage: c.cpuUsage ?? 0,
            gpuUsage: c.gpuUsage ?? 0,
            robotUsage: c.robotUsage ?? 0,
            runningJobs: c.runningJobs ?? 0,
            description: c.description ?? "",
            agentNamespace: c.agentNamespace,
          }),
        );
        const schedulable = list.filter((cluster) =>
          isClusterSchedulable(cluster),
        );
        setAvailableClusters(schedulable);
        setPlacementNamespaces(schedulableNodeNamespaces(list));
        // 即使列表为空也视为加载完成：没有可调度集群时必须阻止继续提交，
        // 而不是沿用复制/编辑任务中已经失效的集群。
        setClustersLoaded(true);
        if (schedulable.length > 0) {
          setRoleResources((prev) => {
            let changed = false;
            const next: Record<string, RoleResource> = {};
            for (const [role, resource] of Object.entries(prev)) {
              const resolved = resolveRoleCluster(
                role,
                resource,
                schedulable,
                sourceRoleIdsRef.current,
              );
              if (resolved) {
                changed = true;
                next[role] = resolved;
              } else {
                next[role] = resource;
              }
            }
            return changed ? next : prev;
          });
        }
      })
      .catch(() => {});
  }, []);

  const fetchStorageClasses = async (cluster?: string) => {
    if (storageClassLoading) return;
    const clusterKey = cluster ?? "";
    if (
      storageClassFetched &&
      lastFetchedStorageClusterRef.current === clusterKey
    )
      return;
    lastFetchedStorageClusterRef.current = clusterKey;
    setStorageClassLoading(true);
    setStorageClassFetched(false);
    try {
      const data = await storageClassesApi.list<{
        storageClassName: string;
        name: string;
        description?: string;
        bucket?: string;
      }>(cluster);
      const storageClassList = Object.values(data).map((sc) => ({
        id: sc.storageClassName,
        name: sc.name,
        description: sc.description || "",
        bucket: sc.bucket || "",
      }));
      setStorageClasses(storageClassList);
    } catch (e) {
      logger.warn("Failed to fetch storage classes", {
        error: e instanceof Error ? e.message : String(e),
      });
      setStorageClasses(
        mockStorageClasses.map(({ id, name, description, bucket }) => ({
          id,
          name,
          description,
          bucket,
        })),
      );
    } finally {
      setStorageClassLoading(false);
      setStorageClassFetched(true);
    }
  };

  const cloneRR: Record<string, RoleResource> = {};
  if (sourceJob) {
    sourceJob.resources.forEach((res) => {
      cloneRR[res.role] = {
        role: res.role,
        cluster: res.cluster,
        nodeSelector: res.nodeSelector,
        replicas: res.replicas,
        cpu: res.cpu,
        memory: res.memory,
        gpu: res.gpu,
        devices: res.devices?.map((d) => ({ ...d })) ?? [],
        placementDevice: res.placementDevice,
        deviceSelectionEdited: true,
        image: res.image,
        prepareScript: res.prepareScript ?? "",
        envs: res.env.map((e) => ({ ...e })),
        mounts: res.mounts.map((m) => ({
          type: m.type ?? "host",
          objectStorage: m.objectStorage ?? "",
          mountPath: m.mountPath ?? "",
          hostPath: m.hostPath ?? m.objectStorage ?? "",
          pvcSizeGb: m.pvcSizeGb ?? 10,
          ...(m.rawVolume ? { rawVolume: m.rawVolume } : {}),
        })),
        ...(res.advanced?.sharedMemorySize
          ? { advanced: { sharedMemorySize: res.advanced.sharedMemorySize } }
          : {}),
      };
    });
  }
  const defaultRoleResources: Record<string, RoleResource> = {};
  if (!sourceJob) {
    roles.forEach((entry, index) => {
      defaultRoleResources[entry.id] = {
        role: entry.name,
        cluster: defaultCluster,
        nodeSelector: "",
        replicas: 0,
        cpu: "",
        memory: "",
        gpu: index === 0 ? "4" : "0",
        devices: [],
        image: "",
        prepareScript: "",
        envs: [],
        mounts: [],
      };
    });
  }
  const [roleResources, setRoleResources] = useState<
    Record<string, RoleResource>
  >(sourceJob ? cloneRR : defaultRoleResources);
  const [placementModes, setPlacementModes] = useState<
    Record<string, PlacementMode>
  >(() => {
    if (!sourceJob) return {};
    // 调度方式以任务上持久化的记录为准。早期创建的任务没有这条记录，只能回退到
    // 「没有 nodeSelector 就当作自动选择」这一历史推断；两种方式写出的
    // nodeSelector 完全相同，无法从中反推出用户当初选的是哪一种。
    const modes: Record<string, PlacementMode> = {};
    sourceJob.resources.forEach((resource) => {
      const persisted = sourceJob.placementModes?.[resource.role];
      if (persisted) {
        modes[resource.role] = persisted;
        return;
      }
      if (
        Object.keys(parseNodeSelectorStr(resource.nodeSelector)).length === 0
      ) {
        modes[resource.role] = "model";
      }
    });
    return modes;
  });
  const [activeRoleTab, setActiveRoleTab] = useState<string>(
    roles[0]?.id ?? "",
  );
  // 原集群已不可调度的角色，仅用于提示，不改变其已保存的选择。只有恢复结束后
  // 才判定：恢复前角色上的 cluster 是空的，此时既不算「显式选择」也不算失效。
  const unavailableRoles = useMemo(() => {
    if (!recoveryDone || !clustersLoaded) return [];
    return Object.entries(roleResources)
      .filter(
        ([role, resource]) =>
          sourceRoleIdsRef.current.has(role) &&
          resource.cluster !== "" &&
          !isSchedulableClusterValue(resource.cluster, availableClusters),
      )
      .map(([role]) => role);
  }, [roleResources, recoveryDone, clustersLoaded, availableClusters]);
  const roleConfigTopRef = useRef<HTMLDivElement>(null);

  const selectRole = (role: string, scrollToTop = false) => {
    setActiveRoleTab(role);
    if (scrollToTop) {
      window.requestAnimationFrame(() => {
        const modalBody =
          roleConfigTopRef.current?.closest<HTMLElement>(".modal-body");
        if (modalBody) modalBody.scrollTop = 0;
      });
    }
  };

  // ray head 只能是单 pod 任务：replicas 为 1（未配置时按 1 处理）。
  const roleReplicas = (role: string) => {
    const rr = roleResources[role];
    if (!rr) return 1;
    const value = Number(rr.replicas);
    return Number.isFinite(value) && value > 0 ? value : 1;
  };
  const canBeHeader = (role: string) => roleReplicas(role) === 1;
  const selectHeaderRole = (role: string) => {
    if (!canBeHeader(role)) return;
    setHeaderRole(role);
  };
  // 修改副本数可能让已选 Header 失效。此时回退到第一个单 Pod 角色，
  // 避免校验失败后被弹回没有 Header 选择控件的步骤而无法修正。
  const effectiveHeader = canBeHeader(selectedHeader)
    ? selectedHeader
    : (roles.find((entry) => canBeHeader(entry.id))?.id ?? selectedHeader);

  // 复制/编辑任务时，Job CRD 不携带集群标识，角色的 cluster 初始为空，需要先
  // 按节点选择器恢复。恢复完成前不能补默认集群，否则默认值会被当成用户的显式
  // 选择，反查随即失效。
  useEffect(() => {
    if (recoveryDone || !clustersLoaded || nodesLoading) return;

    setRoleResources((prev) =>
      recoverSourceClusters(
        prev,
        sourceRoleIdsRef.current,
        placementNodes,
        availableClusters,
      ),
    );
    setRecoveryDone(true);
  }, [
    placementNodes,
    availableClusters,
    clustersLoaded,
    nodesLoading,
    recoveryDone,
  ]);

  useEffect(() => {
    if (!recoveryDone || availableClusters.length === 0) return;
    // 只给还没选集群的角色补默认值。已选集群的角色即便当前不可调度也保持原值，
    // 由界面提示用户重新选择，避免复制/编辑任务时静默改写用户的选择。
    setRoleResources((prev) =>
      applyDefaultClusters(prev, availableClusters[0].id),
    );
  }, [availableClusters, recoveryDone]);

  // 复制、编辑或编辑后重启的任务可能保留已经不可用（离线、停用调度、已下架）
  // 或不再属于所选集群的节点。这里直接从表单数据中移除这些节点，确保提交内容
  // 和 YAML 预览不会保留无法承载 Worker 的节点。
  // 集群恢复完成前角色还没有集群，此时裁剪会把原任务在待恢复集群上的节点全部
  // 删掉，因此必须等恢复结束。
  useEffect(() => {
    if (
      !recoveryDone ||
      !clustersLoaded ||
      nodesLoading ||
      allNodes.length === 0
    )
      return;
    setRoleResources((prev) => {
      let changed = false;
      const next: Record<string, RoleResource> = { ...prev };
      for (const [role, resource] of Object.entries(prev)) {
        const selector = parseNodeSelectorStr(resource.nodeSelector);
        const hostnames = (selector["kubernetes.io/hostname"] ?? "")
          .split(",")
          .map((name) => name.trim())
          .filter(Boolean);
        if (hostnames.length === 0) continue;

        const namespaces = clusterNodeNamespaces(
          resource.cluster,
          availableClusters,
        );
        const selectableNames = new Set(
          placementNodes
            .filter((node) => namespaces.has(node.metadata.namespace ?? ""))
            .filter(
              (node) => nodeAvailabilityState(node).kind !== "unavailable",
            )
            .map((node) => node.metadata.name),
        );
        const keptNames = hostnames.filter((name) => selectableNames.has(name));
        if (keptNames.length === hostnames.length) continue;

        // 只裁剪 hostname，保留源任务中的其他节点选择条件。
        if (keptNames.length > 0) {
          selector["kubernetes.io/hostname"] = keptNames.join(",");
        } else {
          delete selector["kubernetes.io/hostname"];
        }
        next[role] = {
          ...resource,
          nodeSelector: selectorToStr(selector),
          // 自动选择模式的 Worker 数量是独立配置；指定节点模式下每个选中的
          // 节点对应一个 Worker，仅在副本数与节点数一致时随选择同步，避免
          // 改写通过 API 提交的、两者不一致的配置。
          ...(placementModes[role] === "model" ||
          Number(resource.replicas) !== hostnames.length
            ? {}
            : { replicas: keptNames.length }),
        };
        changed = true;
      }
      return changed ? next : prev;
    });
  }, [
    allNodes,
    availableClusters,
    clustersLoaded,
    nodesLoading,
    placementModes,
    placementNodes,
    recoveryDone,
  ]);

  useEffect(() => {
    if (!activeRoleTab) return;
    const rr = roleResources[activeRoleTab];
    if (!rr) return;
    const hasStorageMount = rr.mounts.some((m) => m.type === "storage");
    if (hasStorageMount && rr.cluster) {
      fetchStorageClasses(rr.cluster);
    }
  }, [activeRoleTab, roleResources, availableClusters]);

  const onTypeChange = (next: JobType) => {
    setType(next);
    // 复制、编辑或编辑后重启时，角色及其资源来自源任务，是用户已经确认过的配置。
    // 此时任务类型只是一个标签，切换它不得改写角色列表：否则每切换一次都会把新
    // 类型的默认角色追加进来，重复累积已有角色。
    if (sourceJob) return;
    const templateEntries: RoleEntry[] = ROLE_TEMPLATES[next].map((name) => ({
      id: name,
      name,
    }));
    setRoles(templateEntries);
    setHeaderRole(templateEntries[0]?.id ?? "");
    setActiveRoleTab(templateEntries[0]?.id ?? "");
    const newRR: Record<string, RoleResource> = {};
    templateEntries.forEach((entry, index) => {
      newRR[entry.id] = roleResources[entry.id] ?? {
        role: entry.name,
        cluster: defaultCluster,
        nodeSelector: "",
        replicas: 0,
        cpu: "",
        memory: "",
        gpu: index === 0 ? "4" : "0",
        devices: [],
        image: "",
        prepareScript: "",
        envs: [],
        mounts: [],
      };
    });
    setRoleResources(newRR);
  };

  const addRole = () => {
    roleSeq += 1;
    const id = `role-${roleSeq}`;
    setRoles((prev) => [...prev, { id, name: "" }]);
    setRoleResources((prev) => ({
      ...prev,
      [id]: {
        role: "",
        cluster: defaultCluster,
        nodeSelector: "",
        replicas: 0,
        cpu: "",
        memory: "",
        gpu: "0",
        devices: [],
        image: "",
        prepareScript: "",
        envs: [],
        mounts: [],
      },
    }));
  };
  const removeRole = (id: string) => {
    if (roles.length === 0) return;
    setRoles((prev) => prev.filter((entry) => entry.id !== id));
    setRoleResources((prev) => {
      const next = { ...prev };
      delete next[id];
      return next;
    });
    if (headerRole === id) setHeaderRole(roles[0]?.id ?? "");
  };
  // 角色名随输入即时提交；合法性（空/超长/格式/重复）统一由下一步校验拦截，
  // 此处不做静默拒绝，避免粘贴或快速点击下一步时丢失修改。
  const renameRole = (id: string, newName: string) => {
    setRoles((prev) =>
      prev.map((entry) =>
        entry.id === id ? { ...entry, name: newName } : entry,
      ),
    );
    setRoleResources((prev) => {
      const rr = prev[id];
      if (!rr) return prev;
      return {
        ...prev,
        [id]: {
          ...rr,
          role: newName.trim(),
          envs: rr.envs.map((e) =>
            e.key === "RLARK_TASK_ROLE" ? { ...e, value: newName.trim() } : e,
          ),
        },
      };
    });
  };

  const updateRR = (role: string, field: keyof RoleResource, v: any) => {
    setRoleResources((prev) => ({
      ...prev,
      [role]: {
        ...prev[role],
        ...(field === "devices"
          ? {
              placementDevice: "",
              automaticDevice: undefined,
              deviceSelectionEdited: true,
            }
          : {}),
        [field]: v,
      },
    }));
  };
  const updateRREnv = (
    role: string,
    i: number,
    field: "key" | "value",
    v: string,
  ) => {
    setRoleResources((prev) => {
      const rr = prev[role];
      const next = [...rr.envs];
      next[i] = { ...next[i], [field]: v };
      return { ...prev, [role]: { ...rr, envs: next } };
    });
  };
  const addRREnv = (role: string) => {
    setRoleResources((prev) => ({
      ...prev,
      [role]: {
        ...prev[role],
        envs: [...prev[role].envs, { key: "", value: "" }],
      },
    }));
  };
  const removeRREnv = (role: string, i: number) => {
    setRoleResources((prev) => ({
      ...prev,
      [role]: {
        ...prev[role],
        envs: prev[role].envs.filter((_, idx) => idx !== i),
      },
    }));
  };
  const updateRRMount = (
    role: string,
    i: number,
    field: "objectStorage" | "mountPath" | "type" | "hostPath" | "pvcSizeGb",
    v: string | number,
  ) => {
    setRoleResources((prev) => {
      const rr = prev[role];
      const next = [...rr.mounts];
      next[i] = { ...next[i], [field]: v };
      return { ...prev, [role]: { ...rr, mounts: next } };
    });
  };
  const addRRMount = (role: string) => {
    setRoleResources((prev) => {
      const rr = prev[role];
      const newMounts = [
        ...rr.mounts,
        {
          type: "host" as const,
          objectStorage: "",
          mountPath: "",
          hostPath: "",
          pvcSizeGb: 10,
        },
      ];
      return { ...prev, [role]: { ...rr, mounts: newMounts } };
    });
  };
  const removeRRMount = (role: string, i: number) => {
    setRoleResources((prev) => {
      const rr = prev[role];
      const newMounts = rr.mounts.filter((_, idx) => idx !== i);
      return { ...prev, [role]: { ...rr, mounts: newMounts } };
    });
  };
  const [advancedOpen, setAdvancedOpen] = useState<Record<string, boolean>>(
    () =>
      Object.fromEntries(
        Object.entries(roleResources)
          .filter(
            ([, rr]) =>
              !!rr.advanced?.sharedMemorySize || rr.devices.length > 0,
          )
          .map(([roleId]) => [roleId, true]),
      ),
  );
  const shmCapacityForRole = (roleId: string): number => {
    const rr = roleResources[roleId];
    if (!rr) return 0;
    const selector = parseNodeSelectorStr(rr.nodeSelector);
    const hostnames = (selector["kubernetes.io/hostname"] ?? "")
      .split(",")
      .map((name) => name.trim())
      .filter(Boolean);
    if (hostnames.length === 0) return 0;
    const namespaces = clusterNodeNamespaces(rr.cluster, availableClusters);
    const selectedNodes = placementNodes.filter(
      (node) =>
        namespaces.has(node.metadata.namespace ?? "") &&
        hostnames.includes(node.metadata.name),
    );
    if (selectedNodes.length === 0) return 0;
    const minCapacity = Math.min(
      ...selectedNodes.map((node) => {
        const mem = node.status?.capacity?.memory ?? "0";
        return parseMemoryToMi(mem);
      }),
    );
    return minCapacity > 0 ? minCapacity : 0;
  };
  const shmCapacityMi = useMemo(
    () => shmCapacityForRole(activeRoleTab),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [roleResources, activeRoleTab, placementNodes, availableClusters],
  );
  // 共享内存输入框的本地草稿值，让用户可以全部清空后再重新输入；
  // roleResources 里始终保留合法的 "<num>Mi"，避免下游渲染/提交拿到空串。
  const [shmDrafts, setShmDrafts] = useState<Record<string, string>>({});
  const updateRRAdvanced = (
    role: string,
    field: "sharedMemorySize",
    v: string | undefined,
  ) => {
    setRoleResources((prev) => {
      const rr = prev[role];
      const next = { ...rr.advanced };
      if (v === undefined) {
        delete next[field];
      } else {
        next[field] = v;
      }
      return { ...prev, [role]: { ...rr, advanced: next } };
    });
  };

  function renderSSHKeys(keys: SSHUserKey[]) {
    if (!keys.length) return null;
    return (
      <div className="ssh-key-select-list">
        {keys.map((key) => {
          const selected = sshPublicKeys.some(
            (value) => keyMaterial(value) === keyMaterial(key.public_key),
          );
          return (
            <label
              className={`ssh-key-select-option${selected ? " selected" : ""}`}
              key={key.id}
            >
              <input
                type="checkbox"
                checked={selected}
                onChange={() =>
                  setSSHPublicKeys((current) =>
                    selected
                      ? current.filter(
                          (value) =>
                            keyMaterial(value) !== keyMaterial(key.public_key),
                        )
                      : [...current, key.public_key],
                  )
                }
              />
              <span title={key.public_key}>{key.name}</span>
            </label>
          );
        })}
      </div>
    );
  }
  const crd = generateJobCRD({
    name: jobResourceName,
    displayName: jobName.trim(),
    type,
    headerRole:
      roles.find((entry) => entry.id === effectiveHeader)?.name.trim() ?? "",
    roles: roles.map((entry) => entry.name.trim()),
    roleResources: Object.fromEntries(
      roles
        .filter((entry) => entry.name.trim())
        .map((entry) => [entry.name.trim(), roleResources[entry.id]]),
    ),
    runtimeMode,
    runScript,
    domain: "",
    tensorBoardDir,
    sshPublicKey,
    tags,
    // placementModes 按角色条目的 id 索引，而 CR 里的角色名是用户填写的名字，
    // 新建任务时两者并不相同，这里和 roleResources 一样改按角色名索引。
    placementModes: Object.fromEntries(
      roles
        .filter((entry) => entry.name.trim() && placementModes[entry.id])
        .map((entry) => [entry.name.trim(), placementModes[entry.id]]),
    ),
  });
  // 新建时 Job ID 由服务端在提交时生成，前端这个占位名不会出现在最终资源里。
  // 预览里展示它会让用户按一个不存在的名字去查任务，因此直接略去。
  const previewCrd = isEdit
    ? crd
    : {
        ...crd,
        metadata: Object.fromEntries(
          Object.entries(crd.metadata ?? {}).filter(([key]) => key !== "name"),
        ),
      };
  const yaml = toYaml(previewCrd);
  const steps = zh
    ? ["角色和资源", "Worker 配置", "公共配置", "YAML 预览"]
    : ["Roles & Resources", "Worker Config", "Common Config", "YAML Preview"];

  const validateStep = (targetStep: number) => {
    if (
      targetStep === 3 &&
      (sshEnabled || (cloneKeys && !initializedSSH.current)) &&
      !sshKeysLoaded
    ) {
      return zh
        ? "请先加载当前租户的 SSH 公钥目录，再提交已选公钥。"
        : "Load this tenant’s SSH key directory before submitting selected keys.";
    }
    if (targetStep === 3 && sshEnabled && !sshPublicKeys.length)
      return zh
        ? "请选择至少一把公钥或关闭 SSH 访问。"
        : "Select at least one key or turn off SSH access.";
    if (targetStep === 1) {
      const trimmedName = jobName.trim();
      if (!trimmedName) return zh ? "请输入任务名称。" : "Enter a job name.";
      if (trimmedName.length > JOB_DISPLAY_NAME_MAX_LENGTH)
        return zh
          ? `任务名称不能超过 ${JOB_DISPLAY_NAME_MAX_LENGTH} 个字符。`
          : `Job name cannot exceed ${JOB_DISPLAY_NAME_MAX_LENGTH} characters.`;
      if (!isValidJobDisplayName(trimmedName))
        return zh
          ? "名称格式不正确，仅支持中英文、数字以及-_."
          : "Invalid name format. Only Chinese/English letters, digits, -, _ and . are allowed.";
      if (roles.length === 0)
        return zh ? "至少添加一个角色。" : "Add at least one role.";
      const names = roles.map((entry) => entry.name.trim());
      const normalizedRoles = names.map((name) => name.toLowerCase());
      if (normalizedRoles.some((name) => !name))
        return zh ? "角色名称不能为空。" : "Role names cannot be empty.";
      if (names.some((name) => name.length > ROLE_NAME_MAX_LENGTH))
        return zh
          ? `角色名称不能超过 ${ROLE_NAME_MAX_LENGTH} 个字符。`
          : `Role names cannot exceed ${ROLE_NAME_MAX_LENGTH} characters.`;
      if (names.some((name) => !isValidRoleName(name)))
        return zh
          ? "名称格式不正确，仅支持中英文、数字以及-_."
          : "Invalid name format. Only Chinese/English letters, digits, -, _ and . are allowed.";
      if (new Set(normalizedRoles).size !== normalizedRoles.length)
        return zh ? "角色名称不能重复。" : "Role names must be unique.";
      if (
        !effectiveHeader ||
        !roles.some((entry) => entry.id === effectiveHeader)
      )
        return zh ? "请选择 Header 角色。" : "Select a header role.";
    }

    if (targetStep === 2) {
      for (const entry of roles) {
        const resource = roleResources[entry.id];
        const role = entry.name || (zh ? "未命名角色" : "Unnamed role");
        if (!resource?.cluster)
          return zh
            ? `请为 ${role} 选择集群。`
            : `Select a cluster for ${role}.`;
        // 复制或编辑的任务可能保留一个已停止调度/已删除的集群。它不会出现在
        // 集群下拉框中，必须要求重新选择，否则任务创建后无法被调度。
        if (
          clustersLoaded &&
          !isSchedulableClusterValue(resource.cluster, availableClusters)
        )
          return zh
            ? `${role} 选择的集群已停止调度或不可用，请重新选择集群。`
            : `The cluster selected for ${role} is not schedulable. Select another cluster.`;
        if (!resource.image.trim())
          return zh ? `请为 ${role} 输入镜像。` : `Enter an image for ${role}.`;
        if (imageReferenceHasWhitespace(resource.image))
          return zh
            ? `${role} 的镜像地址不能包含空格或其他空白字符。`
            : `The image reference for ${role} cannot contain spaces or other whitespace.`;
        if (
          !Number.isFinite(Number(resource.replicas)) ||
          resource.replicas < 1
        )
          return zh
            ? `${role} 的副本数必须大于 0。`
            : `The replica count of ${role} must be greater than 0.`;
        const selector = parseNodeSelectorStr(resource.nodeSelector);
        const selectedNames = (selector["kubernetes.io/hostname"] ?? "")
          .split(",")
          .map((name) => name.trim())
          .filter(Boolean);
        const clusterNamespaces = clusterNodeNamespaces(
          resource.cluster,
          availableClusters,
        );
        const clusterNodes = placementNodes.filter((node) =>
          clusterNamespaces.has(node.metadata.namespace ?? ""),
        );
        const selectedNodes = clusterNodes.filter((node) =>
          selectedNames.includes(node.metadata.name),
        );
        // 源任务的节点选择器可能指向已停止调度集群中的节点。即使集群选择
        // 已被替换为一个可用集群，也不能带着这些失效的 hostname 提交。
        if (
          clustersLoaded &&
          !nodesLoading &&
          selectedNames.length > selectedNodes.length
        )
          return zh
            ? `${role} 选择的节点已不可调度或不属于所选集群，请重新选择节点。`
            : `${role} has selected nodes that are not schedulable in the selected cluster. Select the nodes again.`;
        const selectorKeys = Object.keys(selector);
        const selectorMatches = (node: (typeof clusterNodes)[number]) =>
          matchNodeSelector(node, selector);
        const matchedNodes =
          selectorKeys.length > 0 && clustersLoaded && !nodesLoading
            ? clusterNodes.filter((node) => selectorMatches(node) === "matched")
            : [];
        if (
          selectorKeys.length > 0 &&
          clustersLoaded &&
          !nodesLoading &&
          matchedNodes.length === 0
        ) {
          // 「节点没上报标签」与「标签值不符」是两种完全不同的故障：前者通常
          // 意味着 Node CRD 未升级，让用户去改节点选择只会白费力气。
          const unreported = clusterNodes.filter(
            (node) => selectorMatches(node) === "unreported",
          ).length;
          if (unreported > 0)
            return zh
              ? `${role} 的节点选择无法判定：当前集群有 ${unreported} 个节点未上报 status.observedNodeLabels，通常是 Node CRD 未升级或数据面 Agent 尚未上报，请先升级 CRD 后重试。`
              : `The node selection of ${role} cannot be evaluated: ${unreported} Nodes in the selected cluster have not reported status.observedNodeLabels, which usually means the Node CRD is outdated or the Agent has not reported yet. Upgrade the CRD and retry.`;
          return zh
            ? `${role} 的节点选择条件在当前集群没有匹配到可调度节点，请重新选择集群或节点。`
            : `${role}'s node selector matches no schedulable nodes in the selected cluster. Adjust its cluster or node selector.`;
        }
        const deviceError = deviceRequestError(
          resource.devices,
          placementDevice(resource),
        );
        if (deviceError)
          return zh
            ? `${role} 的设备资源名必须来自具身资源，不能重复，内部申请量须为正整数。`
            : `${role}: use unique embodied device resources with positive integer requests.`;
        const primaryDevice = resource.devices.find(
          (device) => device.name === placementDevice(resource),
        );
        const resourceRequest =
          resource.gpu && resource.gpu !== "0"
            ? { key: "nvidia.com/gpu", amount: Number(resource.gpu) }
            : primaryDevice
              ? {
                  key: primaryDevice.name,
                  amount: Number(primaryDevice.quantity),
                }
              : null;
        if (resourceRequest && selectedNodes.length > 0) {
          const freeByNode = selectedNodes.map((node) => {
            const allocatable = Number(
              node.status?.allocatable?.[resourceRequest.key] ?? 0,
            );
            const used = node.status?.used?.[resourceRequest.key];
            const nodeKey = `${node.metadata.namespace ?? ""}/${node.metadata.name}`;
            return availableResource(
              String(allocatable),
              used,
              reclaimableResources[nodeKey]?.[resourceRequest.key],
            );
          });
          const available = freeByNode.reduce((sum, value) => sum + value, 0);
          const requested = resource.replicas * resourceRequest.amount;
          if (requested > available)
            return zh
              ? `${role} 申请 ${requested} 个资源，但所选资源池当前仅可用 ${available} 个。`
              : `${role} requests ${requested} resources, but only ${available} are free.`;
          if (freeByNode.every((free) => free < resourceRequest.amount))
            return zh
              ? `${role} 每个 Worker 申请 ${resourceRequest.amount} 个资源，但没有单个节点能够满足。`
              : `No node can satisfy ${role}'s per-worker request of ${resourceRequest.amount}.`;
        }
        for (const mount of resource.mounts) {
          // opaque 挂载按原始卷定义原样提交，表单不校验其来源字段。
          if (mount.type === "opaque") continue;
          if (!mount.mountPath.trim())
            return zh
              ? `${role} 的挂载目录不能为空。`
              : `${role} has a mount without a target path.`;
          if (mount.type === "host" && !mount.hostPath.trim())
            return zh
              ? `${role} 的主机目录不能为空。`
              : `${role} has an empty host path.`;
          if (mount.type === "storage" && !mount.objectStorage.trim())
            return zh
              ? `${role} 需要选择对象存储。`
              : `${role} needs an object storage class.`;
          if (mount.type === "storage") {
            const size = Number(mount.pvcSizeGb);
            if (isNaN(size) || size < 1 || size > 200) {
              return zh
                ? `${role} 的存储大小必须在 1 到 200 Gi 之间。`
                : `${role}'s PVC size must be between 1 and 200 Gi.`;
            }
          }
        }
        const shmSize = resource?.advanced?.sharedMemorySize;
        if (shmSize) {
          const shmMi = Number(parseQuantityMi(shmSize));
          const capacity = shmCapacityForRole(entry.id);
          if (shmMi > 0 && capacity > 0 && shmMi > capacity)
            return zh
              ? `${role} 的共享内存 ${formatMi(shmMi)} 超出所选节点内存上限 ${formatMi(capacity)}，请调小共享内存或更换节点。`
              : `${role}'s shared memory ${formatMi(shmMi)} exceeds the selected nodes' memory limit ${formatMi(capacity)}. Reduce the shared memory or pick other nodes.`;
        }
      }
      if (effectiveHeader && !canBeHeader(effectiveHeader))
        return zh
          ? `Header 角色 ${effectiveHeader} 只能有一个 Pod（副本数需为 1），请将其副本数改为 1 或改选其他单 Pod 角色作为 Header。`
          : `The header role ${effectiveHeader} must have exactly one pod (replicas must be 1). Set its replicas to 1 or choose another single-pod role as the header.`;
    }

    if (targetStep === 3 && !runScript.trim())
      return zh ? "请输入运行命令。" : "Enter a run command.";
    return "";
  };

  const goToStep = (nextStep: number) => {
    if (nextStep <= step) {
      setError("");
      if (nextStep === 3) setSSHDirectoryRetry((n) => n + 1);
      setStep(nextStep);
      return;
    }
    for (let currentStep = 1; currentStep < nextStep; currentStep += 1) {
      const message = validateStep(currentStep);
      if (message) {
        setError(message);
        setErrorNonce((n) => n + 1);
        setStep(currentStep);
        return;
      }
    }
    setError("");
    if (nextStep === 3) setSSHDirectoryRetry((n) => n + 1);
    setStep(nextStep);
  };

  const refreshEditTarget = async () => {
    if (!editTarget) return;
    setEditRecovery({ refreshing: true });
    try {
      const candidate = await jobsApi.refreshEditTarget(editTarget);
      setEditRecovery(
        candidate
          ? { candidate }
          : {
              message: zh
                ? "仍读到原版本；如果任务刚恢复，请稍后再刷新。"
                : "The same version was returned. If the Job was just restored, refresh again shortly.",
            },
      );
    } catch (e) {
      setEditRecovery({ message: e instanceof Error ? e.message : String(e) });
    }
  };

  const handleSubmit = async () => {
    if (editRecovery?.refreshing || editRecovery?.candidate) return;
    for (let currentStep = 1; currentStep <= 3; currentStep += 1) {
      const message = validateStep(currentStep);
      if (message) {
        setError(message);
        setErrorNonce((n) => n + 1);
        setStep(currentStep);
        return;
      }
    }
    setSubmitting(true);
    setError("");
    try {
      const requestBody =
        isEdit && restartAfterSave
          ? {
              ...crd,
              metadata: {
                ...crd.metadata,
                annotations: {
                  ...crd.metadata?.annotations,
                  "rlark.io/restarted-at": new Date().toISOString(),
                },
              },
              spec: { ...crd.spec, suspended: false },
            }
          : crd;
      // The directory and the write must keep the same scope even if the
      // session default changes while a clone or edit is in flight.
      const keyHeaders =
        sshPublicKeys.length && keyTenantID
          ? { "X-RLark-Tenant": keyTenantID }
          : undefined;
      const savedJob = editTarget
        ? await jobsApi.replaceEdited(editTarget, requestBody, keyHeaders)
        : await jobsApi.create(requestBody, keyHeaders);
      onSuccess(
        isEdit
          ? restartAfterSave
            ? zh
              ? "任务已保存并提交重启"
              : "Job saved and restart submitted"
            : zh
              ? "任务修改成功"
              : "Job updated successfully"
          : zh
            ? "任务提交成功"
            : "Job submitted successfully",
        savedJob.metadata?.name ?? (isEdit ? editJob!.name : jobResourceName),
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setErrorNonce((n) => n + 1);
      if (editTarget) setEditRecovery({});
      else if (sshEnabled) {
        setSSHDirectoryRetry((n) => n + 1);
        setStep(3);
      }
    } finally {
      setSubmitting(false);
    }
  };

  const candidate = editRecovery?.candidate;
  return (
    // 表单内容无法恢复，遮罩点击不关闭弹层；关闭入口为右上角按钮、取消按钮和 Esc。
    <div className="modal-backdrop">
      <div className="modal create-job-modal" role="dialog" aria-modal="true">
        <div className="modal-head">
          <div>
            <span className="eyebrow">
              {isEdit
                ? restartAfterSave
                  ? zh
                    ? "编辑后重启"
                    : "EDIT & RESTART"
                  : zh
                    ? "编辑任务"
                    : "EDIT JOB"
                : "NEW JOB"}
            </span>
            <h2>
              {isEdit
                ? restartAfterSave
                  ? zh
                    ? "编辑并重启任务"
                    : "Edit and restart job"
                  : zh
                    ? "编辑任务"
                    : "Edit Job"
                : c.jobs.createTitle}
            </h2>
          </div>
          <button
            className="icon-button"
            onClick={onClose}
            aria-label={zh ? "关闭创建任务" : "Close job creator"}
            disabled={submitting}
          >
            ×
          </button>
        </div>
        <div className="create-stepper">
          {steps.map((label, index) => (
            <button
              key={label}
              className={step >= index + 1 ? "active" : ""}
              onClick={() => goToStep(index + 1)}
            >
              <span>{index + 1}</span>
              {label}
            </button>
          ))}
        </div>
        <div className="modal-body create-job-body">
          {error && (
            <div
              className="form-error-banner"
              ref={errorBannerRef}
              role="alert"
            >
              {error}
            </div>
          )}
          {editTarget && editRecovery && (
            <div className="form-error-banner" aria-live="polite">
              {candidate ? (
                <>
                  <p>
                    {candidate.uid !== editTarget.uid
                      ? zh
                        ? "这是同名的不同实例。确认要将当前编辑应用到它吗？"
                        : "This is a different Job with the same name. Apply your edits to this instance?"
                      : zh
                        ? "此任务已有新版本。继续使用当前草稿可能覆盖其他修改。"
                        : "This Job has a newer version. Keeping your draft may overwrite other changes."}
                  </p>
                  <div>{candidate.name}</div>
                  <div>
                    {zh ? "原目标" : "Original"}: UID {editTarget.uid} · RV{" "}
                    {editTarget.resourceVersion}
                  </div>
                  <div>
                    {zh ? "新目标" : "New target"}: UID {candidate.uid} · RV{" "}
                    {candidate.resourceVersion}
                  </div>
                  <button
                    type="button"
                    className="secondary-button"
                    onClick={() => {
                      setEditTarget(candidate);
                      setEditRecovery(null);
                      setError("");
                    }}
                  >
                    {zh
                      ? "绑定此版本并保留编辑"
                      : "Use this version and keep edits"}
                  </button>
                  <button
                    type="button"
                    className="secondary-button"
                    onClick={() => setEditRecovery({})}
                  >
                    {zh ? "取消" : "Cancel"}
                  </button>
                </>
              ) : (
                <>
                  <p>
                    {zh
                      ? "草稿已保留。如果任务已从归档恢复，请刷新实例后重试。"
                      : "Your edits are preserved. If the Job was restored, refresh its identity before retrying."}
                  </p>
                  <button
                    type="button"
                    className="secondary-button"
                    disabled={editRecovery.refreshing || submitting}
                    onClick={refreshEditTarget}
                  >
                    {editRecovery.refreshing
                      ? zh
                        ? "刷新中…"
                        : "Refreshing…"
                      : zh
                        ? "刷新实例"
                        : "Refresh instance"}
                  </button>
                  {editRecovery.message && <p>{editRecovery.message}</p>}
                </>
              )}
            </div>
          )}
          {step === 1 && (
            <>
              <div className="form-row">
                <label>
                  {zh ? "任务名称" : "Job Name"}
                  <input
                    value={jobName}
                    maxLength={JOB_DISPLAY_NAME_MAX_LENGTH}
                    className={jobNameInvalid ? "input-invalid" : undefined}
                    placeholder={
                      zh
                        ? "请输入名称,支持1-64字符,中英文、数字以及-_."
                        : "Enter a name (1-64 chars; Chinese/English, digits, -, _ and .)"
                    }
                    onChange={(e) => setJobName(e.target.value)}
                  />
                  <small className="field-error job-name-field-error">
                    {jobNameInvalid
                      ? zh
                        ? "名称格式不正确，仅支持中英文、数字以及-_."
                        : "Invalid name format. Only Chinese/English letters, digits, -, _ and . are allowed."
                      : ""}
                  </small>
                </label>
                <label>
                  {zh ? "任务类型" : "Job Type"}
                  <select
                    value={type}
                    onChange={(e) => onTypeChange(e.target.value as JobType)}
                  >
                    <option value="RL">{c.jobType.RL}</option>
                    <option value="DataCollection">
                      {c.jobType.DataCollection}
                    </option>
                    <option value="Evaluation">{c.jobType.Evaluation}</option>
                    <option value="Custom">{c.jobType.Custom}</option>
                  </select>
                </label>
              </div>
              <div className="form-section">
                <div className="form-section-head">
                  <strong>{zh ? "角色列表" : "Roles"}</strong>
                  <small>
                    {zh
                      ? "点击选择 Header 角色（仅限单 Pod 的角色），可编辑角色名称、增删角色。"
                      : "Click to select header role (only single-pod roles are allowed). Roles can be renamed, added, or removed."}
                  </small>
                </div>
                <div className="role-edit-list">
                  {roles.map((entry) => {
                    const headerAllowed = canBeHeader(entry.id);
                    const isHeader = effectiveHeader === entry.id;
                    return (
                      <div
                        key={entry.id}
                        className={`role-edit-row ${isHeader ? "active" : ""} ${
                          !headerAllowed ? "disabled" : ""
                        }`}
                        onClick={() => selectHeaderRole(entry.id)}
                        title={
                          !headerAllowed
                            ? zh
                              ? "Header 角色只能有一个 Pod，请将该角色副本数设为 1。"
                              : "The header role must have exactly one pod. Set its replicas to 1."
                            : undefined
                        }
                      >
                        <Check size={14} />
                        <RoleNameInput
                          id={entry.id}
                          value={entry.name}
                          zh={zh}
                          onRename={renameRole}
                        />
                        <small>
                          {isHeader
                            ? "Header"
                            : !headerAllowed
                              ? zh
                                ? "Worker（多 Pod）"
                                : "Worker (multi-pod)"
                              : "Worker"}
                        </small>
                        <button
                          className="icon-button danger"
                          onClick={(e) => {
                            e.stopPropagation();
                            removeRole(entry.id);
                          }}
                        >
                          <X size={14} />
                        </button>
                      </div>
                    );
                  })}
                </div>
                <button
                  className="secondary-button"
                  style={{ marginTop: 8 }}
                  onClick={addRole}
                >
                  <Plus size={14} />
                  {zh ? "添加角色" : "Add Role"}
                </button>
              </div>
            </>
          )}
          {step === 2 &&
            (roles.length === 0 ? (
              <div className="empty-state-hint">
                {zh
                  ? "请先在「角色和资源」步骤中添加角色。"
                  : 'Please add roles in the "Roles & Resources" step first.'}
              </div>
            ) : (
              <>
                <div className="role-config-tabs" ref={roleConfigTopRef}>
                  {roles.map((entry) => (
                    <button
                      key={entry.id}
                      className={activeRoleTab === entry.id ? "active" : ""}
                      onClick={() => selectRole(entry.id, true)}
                    >
                      {entry.name}
                      {effectiveHeader === entry.id && (
                        <span
                          className="role-chip"
                          style={{ marginLeft: 6, fontSize: 10 }}
                        >
                          Header
                        </span>
                      )}
                    </button>
                  ))}
                </div>
                {(() => {
                  const role = activeRoleTab || (roles[0]?.id ?? "");
                  if (!role) return null;
                  const rr = roleResources[role];
                  if (!rr) return null;
                  const deviceOptions = deviceResourceOptions(
                    placementNodes,
                    rr.cluster,
                    reclaimableResources,
                  );
                  const roleName =
                    roles.find((entry) => entry.id === role)?.name ?? "";
                  const imageHasWhitespace = imageReferenceHasWhitespace(
                    rr.image,
                  );
                  const imageErrorId = `image-error-${role.replace(
                    /[^a-zA-Z0-9_-]/g,
                    "-",
                  )}`;
                  return (
                    <div className="role-resource-card" key={role}>
                      <div className="form-section-head">
                        <strong>{roleName}</strong>
                        {effectiveHeader === role && (
                          <span
                            className="role-chip"
                            style={{
                              background: "#f3eefe",
                              color: "var(--blue)",
                            }}
                          >
                            Header
                          </span>
                        )}
                      </div>
                      <section className="worker-config-section worker-placement-section">
                        <header className="worker-config-section-head">
                          <span className="worker-config-section-index">1</span>
                          <div>
                            <div className="worker-placement-title">
                              <strong>
                                {zh
                                  ? "部署位置与资源"
                                  : "Placement & resources"}
                              </strong>
                              {rr.automaticDevice && (
                                <details
                                  className="job-auto-device-hint"
                                  key={rr.automaticDevice}
                                  onBlur={(event) => {
                                    if (
                                      !event.currentTarget.contains(
                                        event.relatedTarget,
                                      )
                                    ) {
                                      event.currentTarget.removeAttribute(
                                        "open",
                                      );
                                    }
                                  }}
                                  onKeyDown={(event) => {
                                    if (
                                      event.key === "Escape" &&
                                      event.currentTarget.open
                                    ) {
                                      event.stopPropagation();
                                      event.preventDefault();
                                      event.currentTarget.removeAttribute(
                                        "open",
                                      );
                                      event.currentTarget
                                        .querySelector("summary")
                                        ?.focus();
                                    }
                                  }}
                                >
                                  <summary
                                    aria-label={
                                      zh
                                        ? "自动设备选择说明"
                                        : "Automatic device selection info"
                                    }
                                  >
                                    <Info size={15} aria-hidden="true" />
                                  </summary>
                                  <p className="job-advanced-description">
                                    {zh
                                      ? `已根据节点自动使用设备 ${rr.automaticDevice}，可在高级配置中更换或删除。`
                                      : `Device ${rr.automaticDevice} was selected from nodes. Change or remove it in Advanced.`}
                                  </p>
                                </details>
                              )}
                            </div>
                            <small>
                              {zh
                                ? "选择设备规格和单 Worker 用量，再设置调度方式"
                                : "Choose a device specification and per-Worker request, then set scheduling"}
                            </small>
                          </div>
                        </header>
                        <div className="worker-cluster-field">
                          <span>{zh ? "目标集群" : "Target cluster"}</span>
                          <ClusterSelect
                            clusters={availableClusters}
                            value={rr.cluster}
                            zh={zh}
                            onChange={(newCluster) => {
                              updateRR(role, "cluster", newCluster);
                              if (rr.mounts.some((m) => m.type === "storage")) {
                                fetchStorageClasses(newCluster);
                              }
                            }}
                          />
                          {unavailableRoles.includes(role) && (
                            <p className="field-hint field-hint-warning">
                              {zh
                                ? "该角色原集群已不可调度，已保留原选择；请重新选择一个可调度的集群。"
                                : "The original cluster of this role is no longer schedulable. Its previous selection was preserved; choose a schedulable cluster."}
                            </p>
                          )}
                        </div>
                        <ResourcePlacementPicker
                          zh={zh}
                          cluster={rr.cluster}
                          nodes={placementNodes}
                          loading={nodesLoading}
                          reclaimableResources={reclaimableResources}
                          nodeSelector={rr.nodeSelector}
                          placementMode={placementModes[role]}
                          replicas={rr.replicas}
                          gpu={rr.gpu}
                          devices={rr.devices.filter(
                            (device) =>
                              Boolean(device.name) &&
                              device.name === placementDevice(rr),
                          )}
                          usingDevices={rr.devices.length > 0}
                          onChange={(placement, mode) =>
                            setRoleResources((previous) => ({
                              ...previous,
                              [role]: applyDevicePlacement(
                                previous[role],
                                placement,
                                mode,
                                placementNodes,
                                reclaimableResources,
                              ),
                            }))
                          }
                          onPlacementModeChange={(placementMode) =>
                            setPlacementModes((previous) => ({
                              ...previous,
                              [role]: placementMode,
                            }))
                          }
                        />
                      </section>
                      <section className="worker-config-section worker-runtime-section">
                        <header className="worker-config-section-head">
                          <span className="worker-config-section-index">2</span>
                          <div>
                            <strong>
                              {zh ? "容器运行配置" : "Container runtime"}
                            </strong>
                            <small>
                              {zh
                                ? "配置镜像、启动前脚本、环境变量和存储挂载"
                                : "Configure image, prepare script, environment and storage"}
                            </small>
                          </div>
                        </header>
                        <div className="form-section" style={{ marginTop: 12 }}>
                          <div className="form-section-head">
                            <small>{zh ? "镜像" : "Image"}</small>
                          </div>
                          <div className="image-picker">
                            <input
                              value={rr.image}
                              onFocus={() => {
                                fetchRecentImages();
                                setImagePickerRole(role);
                              }}
                              onChange={(e) => {
                                updateRR(role, "image", e.target.value);
                                setImagePickerRole(role);
                              }}
                              onBlur={() =>
                                window.setTimeout(
                                  () => setImagePickerRole(null),
                                  150,
                                )
                              }
                              className={
                                imageHasWhitespace ? "input-invalid" : undefined
                              }
                              aria-invalid={imageHasWhitespace}
                              aria-describedby={
                                imageHasWhitespace ? imageErrorId : undefined
                              }
                              placeholder={
                                zh
                                  ? "例如：docker.io/library/ubuntu:22.04（需确保集群可访问）"
                                  : "Example: docker.io/library/ubuntu:22.04 (must be cluster-accessible)"
                              }
                            />
                            {imagePickerRole === role &&
                              recentImages.length > 0 && (
                                <div
                                  className="image-picker-list"
                                  role="listbox"
                                >
                                  {recentImages
                                    .filter((item) =>
                                      item.image
                                        .toLowerCase()
                                        .includes(
                                          rr.image.trim().toLowerCase(),
                                        ),
                                    )
                                    .map((item) => (
                                      <button
                                        type="button"
                                        className="image-picker-option"
                                        key={item.image}
                                        onMouseDown={(event) => {
                                          event.preventDefault();
                                          updateRR(role, "image", item.image);
                                          setImagePickerRole(null);
                                        }}
                                      >
                                        <strong>{item.image}</strong>
                                        <small>
                                          {formatImageUsage(
                                            item.lastUsedAt,
                                            item.useCount,
                                            zh,
                                          )}
                                        </small>
                                      </button>
                                    ))}
                                </div>
                              )}
                          </div>
                          {imageHasWhitespace && (
                            <small
                              className="field-validation-error"
                              id={imageErrorId}
                              role="alert"
                            >
                              {zh
                                ? "镜像地址不能包含空格或其他空白字符。"
                                : "Image references cannot contain spaces or other whitespace."}
                            </small>
                          )}
                        </div>
                        <div className="form-section" style={{ marginTop: 12 }}>
                          <div className="form-section-head">
                            <small>
                              {zh
                                ? "准备脚本 (Ray 启动前)"
                                : "Prepare Script (before Ray starts)"}
                            </small>
                          </div>
                          <CodeEditorField
                            value={rr.prepareScript}
                            onChange={(e) =>
                              updateRR(role, "prepareScript", e.target.value)
                            }
                            minHeight={92}
                            label={`${role}/prepare.sh`}
                            placeholder={
                              zh
                                ? "pip install ray[default] or other setup commands"
                                : "pip install ray[default] or other setup commands"
                            }
                          />
                        </div>
                        <div className="form-section" style={{ marginTop: 12 }}>
                          <div className="form-section-head">
                            <small>
                              {zh ? "环境变量" : "Environment Variables"}
                            </small>
                            <button
                              className="secondary-button"
                              onClick={() => addRREnv(role)}
                            >
                              <Plus size={14} />
                              {zh ? "添加" : "Add"}
                            </button>
                          </div>
                          {rr.envs.map((env, index) => (
                            <div className="env-row" key={index}>
                              <input
                                value={env.key}
                                onChange={(e) =>
                                  updateRREnv(
                                    role,
                                    index,
                                    "key",
                                    e.target.value,
                                  )
                                }
                                placeholder="KEY"
                              />
                              <input
                                value={env.value}
                                onChange={(e) =>
                                  updateRREnv(
                                    role,
                                    index,
                                    "value",
                                    e.target.value,
                                  )
                                }
                                placeholder="value"
                              />
                              <button
                                className="icon-button danger"
                                onClick={() => removeRREnv(role, index)}
                              >
                                <X size={14} />
                              </button>
                            </div>
                          ))}
                        </div>
                        <div className="form-section" style={{ marginTop: 12 }}>
                          <div className="form-section-head">
                            <small>{zh ? "存储挂载" : "Volume Mounts"}</small>
                            <button
                              className="secondary-button"
                              onClick={() => addRRMount(role)}
                            >
                              <Plus size={14} />
                              {zh ? "添加" : "Add"}
                            </button>
                          </div>
                          {rr.mounts.map((mount, index) =>
                            mount.type === "opaque" ? (
                              // 表单无法编辑的卷（emptyDir、configMap 等）只读展示，
                              // 提交时按原始定义原样写回。
                              <div className="mount-row" key={index}>
                                <div className="mount-type-toggle">
                                  <button
                                    type="button"
                                    className="active"
                                    disabled
                                  >
                                    {zh ? "其他卷类型" : "Other volume"}
                                  </button>
                                </div>
                                <label className="mount-field-box">
                                  <span>{zh ? "卷定义" : "Volume source"}</span>
                                  <input
                                    value={describeVolumeSource(
                                      mount.rawVolume,
                                    )}
                                    readOnly
                                  />
                                </label>
                                <label className="mount-field-box">
                                  <span>
                                    {zh ? "挂载到 Worker" : "Mount in worker"}
                                  </span>
                                  <input value={mount.mountPath} readOnly />
                                </label>
                                <button
                                  className="icon-button danger"
                                  onClick={() => removeRRMount(role, index)}
                                  title={zh ? "删除" : "Delete"}
                                >
                                  <Trash2 size={14} />
                                </button>
                              </div>
                            ) : (
                              <div className="mount-row" key={index}>
                                <div
                                  className="mount-type-toggle"
                                  onClick={() => {
                                    const next =
                                      mount.type === "storage"
                                        ? "host"
                                        : "storage";
                                    updateRRMount(role, index, "type", next);
                                    if (next === "storage") {
                                      fetchStorageClasses(rr.cluster);
                                    }
                                  }}
                                >
                                  <button
                                    type="button"
                                    className={
                                      mount.type === "host" ? "active" : ""
                                    }
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      updateRRMount(
                                        role,
                                        index,
                                        "type",
                                        "host",
                                      );
                                    }}
                                  >
                                    {zh ? "主机目录" : "Host directory"}
                                  </button>
                                  <button
                                    type="button"
                                    className={
                                      mount.type === "storage" ? "active" : ""
                                    }
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      updateRRMount(
                                        role,
                                        index,
                                        "type",
                                        "storage",
                                      );
                                      fetchStorageClasses(rr.cluster);
                                    }}
                                  >
                                    {zh ? "对象存储" : "Object storage"}
                                  </button>
                                </div>
                                <label className="mount-field-box">
                                  <span>
                                    {mount.type === "storage"
                                      ? zh
                                        ? "对象存储"
                                        : "Object storage"
                                      : zh
                                        ? "主机目录"
                                        : "Host directory"}
                                  </span>
                                  {mount.type === "storage" ? (
                                    <select
                                      value={mount.objectStorage}
                                      onChange={(e) =>
                                        updateRRMount(
                                          role,
                                          index,
                                          "objectStorage",
                                          e.target.value,
                                        )
                                      }
                                    >
                                      <option value="">
                                        {storageClassFetched &&
                                        storageClasses.length === 0
                                          ? zh
                                            ? "无可用存储类"
                                            : "No storage classes"
                                          : zh
                                            ? "选择存储类"
                                            : "Select storage class"}
                                      </option>
                                      {storageClasses.map((sc) => (
                                        <option key={sc.id} value={sc.id}>
                                          {sc.name}
                                        </option>
                                      ))}
                                    </select>
                                  ) : (
                                    <input
                                      value={mount.hostPath}
                                      onChange={(e) =>
                                        updateRRMount(
                                          role,
                                          index,
                                          "hostPath",
                                          e.target.value,
                                        )
                                      }
                                      placeholder="/host/path"
                                    />
                                  )}
                                </label>
                                <label className="mount-field-box">
                                  <span>
                                    {zh ? "挂载到 Worker" : "Mount in worker"}
                                  </span>
                                  <input
                                    value={mount.mountPath}
                                    onChange={(e) =>
                                      updateRRMount(
                                        role,
                                        index,
                                        "mountPath",
                                        e.target.value,
                                      )
                                    }
                                    placeholder="/mnt/data"
                                  />
                                </label>
                                {mount.type === "storage" && (
                                  <label className="mount-field-box mount-size-field">
                                    <span>
                                      {zh ? "存储大小 (Gi)" : "PVC size (Gi)"}
                                    </span>
                                    <input
                                      type="number"
                                      min="1"
                                      max="200"
                                      step="1"
                                      value={mount.pvcSizeGb}
                                      onChange={(e) =>
                                        updateRRMount(
                                          role,
                                          index,
                                          "pvcSizeGb",
                                          e.target.value === ""
                                            ? ""
                                            : Number(e.target.value),
                                        )
                                      }
                                      onBlur={(e) => {
                                        const value = Number(e.target.value);
                                        if (
                                          isNaN(value) ||
                                          value < 1 ||
                                          value > 200
                                        ) {
                                          // 恢复默认值
                                          updateRRMount(
                                            role,
                                            index,
                                            "pvcSizeGb",
                                            10,
                                          );
                                          // 显示错误提示
                                          setError(
                                            zh
                                              ? "存储大小必须在 1 到 200 Gi 之间"
                                              : "PVC size must be between 1 and 200 Gi",
                                          );
                                          setErrorNonce((n) => n + 1);
                                        }
                                      }}
                                    />
                                  </label>
                                )}
                                <button
                                  className="icon-button danger"
                                  onClick={() => removeRRMount(role, index)}
                                  title={zh ? "删除" : "Delete"}
                                >
                                  <Trash2 size={14} />
                                </button>
                              </div>
                            ),
                          )}
                        </div>
                        <div className="form-section job-advanced-section">
                          <button
                            type="button"
                            className="job-advanced-toggle"
                            aria-expanded={Boolean(advancedOpen[role])}
                            aria-controls={`advanced-${role}`}
                            onClick={() =>
                              setAdvancedOpen((prev) => ({
                                ...prev,
                                [role]: !prev[role],
                              }))
                            }
                          >
                            {zh ? "高级配置" : "Advanced"}
                            <ChevronDown size={14} aria-hidden="true" />
                          </button>
                          {advancedOpen[role] && (
                            <div
                              className="job-advanced-content"
                              id={`advanced-${role}`}
                            >
                              <section
                                className="job-device-editor"
                                aria-label={
                                  zh ? "设备配置" : "Device configuration"
                                }
                              >
                                <div className="job-advanced-heading">
                                  <strong>
                                    {zh ? "设备配置" : "Device configuration"}
                                  </strong>
                                  <button
                                    type="button"
                                    className="secondary-button"
                                    onClick={() =>
                                      updateRR(role, "devices", [
                                        ...rr.devices,
                                        { name: "", quantity: "1" },
                                      ])
                                    }
                                  >
                                    <Plus size={14} />
                                    {zh ? "添加设备" : "Add device"}
                                  </button>
                                </div>
                                <p className="job-advanced-description">
                                  {zh
                                    ? "根据节点自动选择设备，可在此更换或删除；选择后每个 Worker 使用设备，不需要填写设备数量。"
                                    : "Devices are selected from eligible nodes. Change or remove them here; no device quantity is needed."}
                                </p>
                                {rr.devices.length === 0 && (
                                  <div className="job-device-empty">
                                    {zh
                                      ? "未配置设备，可按需添加机械臂、相机等设备资源。"
                                      : "No devices configured. Add robot, camera, or other device resources as needed."}
                                  </div>
                                )}
                                <div className="job-device-list">
                                  {rr.devices.map((device, index) => {
                                    const inventory = deviceOptions.find(
                                      (option) => option.name === device.name,
                                    );
                                    const detailsId = `device-details-${role}-${index}`;
                                    return (
                                      <div
                                        key={index}
                                        className="job-device-row"
                                      >
                                        <label className="job-advanced-field">
                                          <span>
                                            {zh
                                              ? "设备资源"
                                              : "Device resource"}
                                          </span>
                                          <select
                                            value={device.name}
                                            aria-describedby={
                                              device.name
                                                ? detailsId
                                                : undefined
                                            }
                                            onChange={(event) =>
                                              updateRR(
                                                role,
                                                "devices",
                                                rr.devices.map((item, i) =>
                                                  i === index
                                                    ? {
                                                        ...item,
                                                        name: event.target
                                                          .value,
                                                        quantity: "1",
                                                      }
                                                    : item,
                                                ),
                                              )
                                            }
                                          >
                                            <option value="">
                                              {deviceOptions.length
                                                ? zh
                                                  ? "选择设备资源"
                                                  : "Select a device resource"
                                                : zh
                                                  ? "当前集群未发现设备"
                                                  : "No devices discovered in this cluster"}
                                            </option>
                                            {!inventory && device.name && (
                                              <option value={device.name}>
                                                {device.name} (
                                                {zh
                                                  ? "当前不可用"
                                                  : "unavailable"}
                                                )
                                              </option>
                                            )}
                                            {deviceOptions.map((option) => (
                                              <option
                                                key={option.name}
                                                value={option.name}
                                                disabled={rr.devices.some(
                                                  (item, i) =>
                                                    i !== index &&
                                                    item.name === option.name,
                                                )}
                                              >
                                                {option.name}
                                              </option>
                                            ))}
                                          </select>
                                        </label>
                                        <button
                                          type="button"
                                          className="icon-button danger job-device-remove"
                                          aria-label={
                                            zh
                                              ? `删除设备 ${index + 1}`
                                              : `Remove device ${index + 1}`
                                          }
                                          title={
                                            zh ? "删除设备" : "Remove device"
                                          }
                                          onClick={() =>
                                            updateRR(
                                              role,
                                              "devices",
                                              rr.devices.filter(
                                                (_, i) => i !== index,
                                              ),
                                            )
                                          }
                                        >
                                          <Trash2 size={15} />
                                        </button>
                                        {device.name && (
                                          <div
                                            className="job-device-details"
                                            id={detailsId}
                                          >
                                            <div className="job-device-resource-summary">
                                              <code>{device.name}</code>
                                              {rr.automaticDevice ===
                                                device.name && (
                                                <span className="job-device-source">
                                                  {zh
                                                    ? "根据节点自动添加"
                                                    : "Added automatically from nodes"}
                                                </span>
                                              )}
                                              <span>
                                                {inventory
                                                  ? zh
                                                    ? `集群空闲 / 总量：${inventory.available} / ${inventory.total}`
                                                    : `Cluster free / total: ${inventory.available} / ${inventory.total}`
                                                  : zh
                                                    ? "当前集群中不可用，请重新选择设备或集群。"
                                                    : "Unavailable in this cluster. Choose another device or cluster."}
                                              </span>
                                            </div>
                                            {inventory && (
                                              <div className="job-device-capacity">
                                                <span>
                                                  {zh
                                                    ? "节点空闲 / 总量"
                                                    : "Node free / total"}
                                                </span>
                                                {inventory.nodes.map((node) => (
                                                  <span
                                                    className="job-device-node"
                                                    key={node.name}
                                                  >
                                                    <span>{node.name}</span>
                                                    <b>
                                                      {node.available} /{" "}
                                                      {node.total}
                                                    </b>
                                                  </span>
                                                ))}
                                              </div>
                                            )}
                                          </div>
                                        )}
                                      </div>
                                    );
                                  })}
                                </div>
                                <p className="job-advanced-description">
                                  {zh
                                    ? "设备访问需要节点已配置 Embodied Runtime；分配设备不代表机器人在线或网络已连通。"
                                    : "Device access requires node-local Embodied Runtime. Allocation does not guarantee robot availability or network connectivity."}
                                </p>
                              </section>
                              <section
                                className="job-shared-memory-settings"
                                aria-label={zh ? "共享内存" : "Shared memory"}
                              >
                                <div className="job-shared-memory-row">
                                  <label className="job-advanced-field">
                                    <strong className="job-advanced-title">
                                      {zh
                                        ? "共享内存 (shm)"
                                        : "Shared memory (shm)"}
                                    </strong>
                                    <div className="job-shared-memory-input">
                                      <input
                                        type="text"
                                        inputMode="numeric"
                                        value={
                                          shmDrafts[role] ??
                                          parseQuantityMi(
                                            rr.advanced?.sharedMemorySize ?? "",
                                          )
                                        }
                                        onChange={(e) => {
                                          const raw = e.target.value.trim();
                                          if (raw === "") {
                                            setShmDrafts((prev) => ({
                                              ...prev,
                                              [role]: "",
                                            }));
                                            updateRRAdvanced(
                                              role,
                                              "sharedMemorySize",
                                              "",
                                            );
                                            return;
                                          }
                                          if (!/^\d+$/.test(raw)) return;
                                          setShmDrafts((prev) => {
                                            const next = { ...prev };
                                            delete next[role];
                                            return next;
                                          });
                                          updateRRAdvanced(
                                            role,
                                            "sharedMemorySize",
                                            `${raw}Mi`,
                                          );
                                        }}
                                        aria-label={
                                          zh
                                            ? "共享内存大小 (Mi)"
                                            : "Shared memory size (Mi)"
                                        }
                                      />
                                      <span>Mi</span>
                                    </div>
                                  </label>
                                  <button
                                    type="button"
                                    className="icon-button danger job-device-remove"
                                    onClick={() => {
                                      setShmDrafts((prev) => {
                                        const next = { ...prev };
                                        delete next[role];
                                        return next;
                                      });
                                      updateRRAdvanced(
                                        role,
                                        "sharedMemorySize",
                                        undefined,
                                      );
                                    }}
                                    title={
                                      zh
                                        ? "清除共享内存配置"
                                        : "Clear shared memory"
                                    }
                                    aria-label={
                                      zh
                                        ? "清除共享内存配置"
                                        : "Clear shared memory"
                                    }
                                  >
                                    <Trash2 size={15} />
                                  </button>
                                </div>
                                {shmCapacityMi > 0 && (
                                  <p
                                    className={`job-advanced-description${Number(parseQuantityMi(rr.advanced?.sharedMemorySize ?? "")) > shmCapacityMi ? " job-advanced-error" : ""}`}
                                  >
                                    {zh
                                      ? `节点内存上限：${formatMi(shmCapacityMi)}`
                                      : `Node memory limit: ${formatMi(shmCapacityMi)}`}
                                  </p>
                                )}
                              </section>
                            </div>
                          )}
                        </div>
                      </section>
                    </div>
                  );
                })()}
              </>
            ))}
          {step === 3 && (
            <>
              <div className="form-section">
                <div className="form-section-head">
                  <strong>{zh ? "选择 Head 节点" : "Select Head"}</strong>
                  <small>
                    {zh
                      ? "系统会从用户指定的 Header 角色里选择第一个 Worker 作为 Header。"
                      : "The first worker of the header role becomes the job header."}
                  </small>
                </div>
                <div className="role-template selectable">
                  {roles.map((entry) => {
                    const headerAllowed = canBeHeader(entry.id);
                    const isHeader = effectiveHeader === entry.id;
                    return (
                      <button
                        key={entry.id}
                        className={isHeader ? "active" : ""}
                        disabled={!headerAllowed}
                        title={
                          !headerAllowed
                            ? zh
                              ? "Header 角色只能有一个 Pod，请将该角色副本数设为 1。"
                              : "The header role must have exactly one pod. Set its replicas to 1."
                            : undefined
                        }
                        onClick={() => selectHeaderRole(entry.id)}
                      >
                        <Check size={13} />
                        {entry.name}
                        <small>
                          {isHeader
                            ? "Header"
                            : !headerAllowed
                              ? zh
                                ? "Worker（多 Pod）"
                                : "Worker (multi-pod)"
                              : "Worker"}
                        </small>
                      </button>
                    );
                  })}
                </div>
              </div>
              <div className="form-section">
                <div className="form-section-head">
                  <small>{zh ? "运行模式" : "Runtime Mode"}</small>
                </div>
                <div className="runtime-mode-select">
                  <button
                    type="button"
                    className={`runtime-mode-option${
                      runtimeMode === "persistent" ? " active" : ""
                    }`}
                    onClick={() => setRuntimeMode("persistent")}
                  >
                    <div className="runtime-mode-icon">∞</div>
                    <div className="runtime-mode-content">
                      <strong>{zh ? "常驻任务" : "Persistent Task"}</strong>
                      <small>
                        {zh
                          ? "任务启动后一直运行，直到手动停止。适合 Ray cluster、参数服务器、长时间训练。"
                          : "Task runs until manually stopped. Suitable for Ray clusters, parameter servers, long-running training."}
                      </small>
                    </div>
                    <Check size={18} />
                  </button>
                  <button
                    type="button"
                    className={`runtime-mode-option${
                      runtimeMode === "ephemeral" ? " active" : ""
                    }`}
                    onClick={() => setRuntimeMode("ephemeral")}
                  >
                    <div className="runtime-mode-icon">⚡</div>
                    <div className="runtime-mode-content">
                      <strong>{zh ? "一次性任务" : "Ephemeral Task"}</strong>
                      <small>
                        {zh
                          ? "任务运行完脚本后自动退出，完成后按 TTL 回收 Job 和 Pod。适合数据处理、评估脚本、批量推理。"
                          : "Task exits after script completion; the Job and Pods are reclaimed according to TTL after completion. Suitable for data processing, evaluation scripts, batch inference."}
                      </small>
                    </div>
                    <Check size={18} />
                  </button>
                </div>
              </div>
              <div className="form-section">
                <label className="ssh-key-select-option">
                  <input
                    type="checkbox"
                    checked={sshEnabled}
                    disabled={!sshKeysLoaded}
                    onChange={(event) => {
                      const enabled = event.target.checked;
                      setSSHEnabled(enabled);
                      setSSHPublicKeys(
                        enabled ? initialJobSSHKeys(sshKeys, cloneKeys) : [],
                      );
                    }}
                  />
                  <strong>{zh ? "启用 SSH 访问" : "Enable SSH access"}</strong>
                </label>
                {sshEnabled && (
                  <>
                    <small>{zh ? "我的公钥" : "My public keys"}</small>
                    {renderSSHKeys(sshKeys)}
                    {editJob &&
                      sshKeysLoaded &&
                      partitionSelectableSSHPublicKeys(
                        sshPublicKeys,
                        sshKeys,
                      ).orphaned.map((key) => (
                        <label className="ssh-key-select-option" key={key}>
                          <input
                            type="checkbox"
                            checked
                            onChange={() =>
                              setSSHPublicKeys((current) =>
                                current.filter((value) => value !== key),
                              )
                            }
                          />
                          <span title={key}>
                            {zh ? "已保存的公钥" : "Saved public key"} · {key}
                          </span>
                        </label>
                      ))}
                  </>
                )}
                {sshDirectoryError && (
                  <small className="field-hint field-hint-warning" role="alert">
                    {zh
                      ? "无法读取个人 SSH 公钥。"
                      : "Your SSH public keys could not be loaded."}{" "}
                    <button
                      type="button"
                      className="text-button"
                      onClick={() => setSSHDirectoryRetry((n) => n + 1)}
                    >
                      {zh ? "重试" : "Retry"}
                    </button>
                  </small>
                )}
                {sshEnabled && sshKeysLoaded && sshKeys.length === 0 && (
                  <small className="field-hint">
                    {zh
                      ? "未找到 SSH 公钥，请先在 SSH 公钥管理页面添加。"
                      : "No SSH keys found. Add keys in the SSH Key Management page first."}
                  </small>
                )}
                {sshPublicKey && (
                  <small className="field-hint">
                    {zh
                      ? "选中的公钥将以换行分隔注入到所有角色 Pod 的 authorized_keys 中。"
                      : "Selected public keys will be newline-separated and injected into all role pods' authorized_keys."}
                  </small>
                )}
              </div>
              <div className="form-section">
                <div className="form-section-head">
                  <small>
                    {zh
                      ? "运行脚本 (Ray 集群就绪后, 仅 Head 节点)"
                      : "Run Script (after Ray cluster ready, head only)"}
                  </small>
                </div>
                <CodeEditorField
                  value={runScript}
                  onChange={(e) => setRunScript(e.target.value)}
                  minHeight={112}
                  label="run.sh"
                  placeholder="python train.py --config /mnt/config/train.yaml"
                />
              </div>
              <div className="form-section">
                <div className="form-section-head">
                  <small>
                    {zh
                      ? "TensorBoard 日志目录 (可选)"
                      : "TensorBoard Log Directory (optional)"}
                  </small>
                </div>
                <input
                  value={tensorBoardDir}
                  onChange={(e) => setTensorBoardDir(e.target.value)}
                  placeholder="/data/tensorboard/train"
                />
              </div>
              <div className="form-section">
                <div className="form-section-head">
                  <small>{zh ? "标签 (可选)" : "Tags (optional)"}</small>
                </div>
                <TagEditor
                  tags={tags}
                  onChange={setTags}
                  suggestions={allJobTags}
                  zh={zh}
                />
              </div>
            </>
          )}
          {step === 4 && (
            <div className="yaml-preview">
              <div>
                <strong>{zh ? "任务 YAML 预览" : "Job YAML Preview"}</strong>
                <small>
                  {zh
                    ? isEdit
                      ? "提交前可检查最终资源定义。"
                      : "提交前可检查最终资源定义。任务 ID（metadata.name）由服务端在提交时生成。"
                    : isEdit
                      ? "Review the final resource definition before submitting."
                      : "Review the final resource definition before submitting. The job ID (metadata.name) is assigned by the server on submit."}
                </small>
              </div>
              <pre>{yaml}</pre>
            </div>
          )}
          <div className="step-actions">
            {step > 1 && (
              <button
                className="secondary-button"
                onClick={() => goToStep(step - 1)}
              >
                {zh ? "上一步" : "Previous"}
              </button>
            )}
            {step < 4 ? (
              (() => {
                const currentRole = activeRoleTab || (roles[0]?.id ?? "");
                const isLastRole = currentRole === roles[roles.length - 1]?.id;
                const showNextRole =
                  step === 2 && roles.length > 1 && !isLastRole;
                return (
                  <button
                    className="primary-button"
                    onClick={() => {
                      if (showNextRole) {
                        const idx = roles.findIndex(
                          (entry) => entry.id === currentRole,
                        );
                        selectRole(roles[idx + 1]?.id ?? "", true);
                        setError("");
                      } else {
                        goToStep(step + 1);
                      }
                    }}
                  >
                    {showNextRole
                      ? zh
                        ? "下一个角色"
                        : "Next Role"
                      : zh
                        ? "下一步"
                        : "Next"}
                  </button>
                );
              })()
            ) : (
              <button
                className="primary-button"
                disabled={
                  submitting ||
                  editRecovery?.refreshing ||
                  !!candidate ||
                  roles.length === 0
                }
                onClick={handleSubmit}
              >
                {submitting
                  ? zh
                    ? "提交中…"
                    : "Submitting…"
                  : zh
                    ? isEdit
                      ? restartAfterSave
                        ? "保存并重启"
                        : "保存修改"
                      : "提交任务"
                    : isEdit
                      ? restartAfterSave
                        ? "Save & Restart"
                        : "Save Changes"
                      : "Submit Job"}
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
import {
  clustersApi,
  imagesApi,
  jobsApi,
  type JobEditTarget,
  sshKeysApi,
  storageClassesApi,
  tasksApi,
} from "../backend";
