import { useState } from "react";
import { Search } from "lucide-react";
import type { CRDNode } from "../types";
import { nodesApi } from "../backend";
import { ApiError } from "../api";
import { categoryLabels } from "../utils/nodes";
import {
  assertSameNode,
  categoryFields,
  feedbackReasonLabel,
  managementFields,
  managementOverridePresent,
  managementPatch,
  managementValue,
  managementValueWithoutOverride,
  metadataFeedbackStatus,
  type MetadataFeedback,
  metadataStateLabel,
  reservedMetadataKey,
  resolveNodeCategories,
  sameStringMap,
} from "../utils/nodeMetadata";
import { NodeEditorDialog } from "./NodeEditorDialog";
import { useConfirm } from "./ConfirmDialog";
import { Pagination } from "./shared";

export function NodeManagementProperties({
  node,
  zh,
  onSaved,
}: {
  node: CRDNode;
  zh: boolean;
  onSaved: () => void;
}) {
  const { confirm: ask, confirmDialog } = useConfirm(zh);
  const [editing, setEditing] = useState<CRDNode>();
  const [rememberedDraft, setRememberedDraft] = useState<CRDNode>();
  const [draft, setDraft] = useState<Record<string, string>>({});
  const [changed, setChanged] = useState<Set<string>>(new Set());
  const [removed, setRemoved] = useState<Set<string>>(new Set());
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const close = async () => {
    if (pending) return;
    if (
      (changed.size || removed.size) &&
      !(await ask({
        message: zh ? "放弃未保存的修改？" : "Discard unsaved changes?",
        confirmLabel: zh ? "放弃修改" : "Discard",
        danger: true,
      }))
    )
      return;
    setEditing(undefined);
    setRememberedDraft(undefined);
  };
  const update = (key: string, value: string) => {
    setDraft((values) => ({ ...values, [key]: value }));
    setChanged((keys) => new Set([...keys, key]));
    setRemoved((keys) => {
      const next = new Set(keys);
      next.delete(key);
      return next;
    });
  };
  const openEditor = () => {
    const categories = resolveNodeCategories(node).categories;
    setEditing(node);
    setRememberedDraft(node);
    setError("");
    setChanged(new Set());
    setRemoved(new Set());
    setDraft(
      Object.fromEntries([
        ...managementFields.map((field) => [
          field.key,
          managementValue(node, field.key),
        ]),
        ...categoryFields.map((category) => [
          `rlark.io/node-category-${category}`,
          categories.includes(category) ? "true" : "false",
        ]),
      ]),
    );
  };
  const removeOverride = async (key: string, label: string) => {
    if (!editing || pending) return;
    if (
      !(await ask({
        message: zh
          ? `移除“${label}”的管理覆盖值？保存后将删除对应注解，并恢复兼容读取（旧标签或数据面观察值）。与保存空字符串不同。`
          : `Remove the management override for ${label}? Saving deletes its annotation and restores compatibility reads (legacy labels or observed values). This differs from saving an empty string.`,
        confirmLabel: zh ? "移除覆盖值" : "Remove override",
        danger: true,
      }))
    )
      return;
    setDraft((values) => ({
      ...values,
      [key]: managementValueWithoutOverride(editing, key),
    }));
    setChanged((keys) => {
      const next = new Set(keys);
      next.delete(key);
      return next;
    });
    setRemoved((keys) => new Set(keys).add(key));
  };
  const save = async () => {
    if (!editing || pending) return;
    setPending(true);
    setError("");
    try {
      const current = await nodesApi.get(editing.metadata.name, {
        namespace: editing.metadata.namespace,
      });
      assertSameNode(editing, current);
      for (const key of new Set([...changed, ...removed])) {
        if (
          current.metadata.annotations?.[key] !==
          editing.metadata.annotations?.[key]
        )
          throw new Error(
            zh
              ? "管理属性已被其他操作修改，请取消并刷新。"
              : "Management properties changed concurrently. Cancel and refresh.",
          );
      }
      const annotations = managementPatch(current, draft, changed, removed);
      if (Object.keys(annotations).length)
        await nodesApi.patch(
          editing.metadata.name,
          {
            metadata: {
              uid: current.metadata.uid,
              resourceVersion: current.metadata.resourceVersion,
              annotations,
            },
          },
          editing.metadata.namespace,
        );
      setEditing(undefined);
      setRememberedDraft(undefined);
      onSaved();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPending(false);
    }
  };
  const resolution = resolveNodeCategories(node);
  const categories = resolution.categories;
  return (
    <section className="panel node-properties-panel">
      <div className="enrollment-text-head">
        <div>
          <span className="eyebrow">{zh ? "纳管信息" : "Management"}</span>
          <h3>{zh ? "管理属性" : "Management properties"}</h3>
        </div>
        <button
          className="primary-button"
          disabled={!node.metadata.uid}
          onClick={openEditor}
        >
          {zh ? "编辑管理属性" : "Edit properties"}
        </button>
      </div>
      <p className="muted">
        {zh
          ? "管理面描述，与数据面标签／注解独立。清空字段保留显式空值，不恢复历史读取值；移除覆盖值会删除注解并恢复兼容读取。"
          : "Management descriptions are separate from data-plane metadata. Clearing retains an explicit empty value without restoring legacy values; removing an override deletes the annotation and restores compatibility reads."}
      </p>
      <p className="muted node-metadata-warning">
        {zh
          ? "不要在此保存凭据、私钥或其他秘密；注解不会被当作 Secret 保护。"
          : "Do not store credentials, private keys, or other secrets here; annotations are not protected as Secrets."}
      </p>
      <dl className="node-property-facts">
        {managementFields.map((field) => (
          <div key={field.key}>
            <dt>{zh ? field.zh : field.en}</dt>
            <dd>
              {managementValue(node, field.key) || (zh ? "未设置" : "Not set")}
            </dd>
          </div>
        ))}
        <div>
          <dt>{zh ? "节点分类" : "Categories"}</dt>
          <dd>
            {resolution.error ? (
              <span className="cert-error" role="alert">
                {zh ? "分类解析错误" : "Category parse error"}:{" "}
                {resolution.error}
              </span>
            ) : categories.length ? (
              categories
                .map((category) => categoryLabels[category][zh ? "zh" : "en"])
                .join(" · ")
            ) : zh ? (
              "未设置"
            ) : (
              "Not set"
            )}
          </dd>
        </div>
      </dl>
      {editing && rememberedDraft && (
        <NodeEditorDialog
          title={zh ? "编辑管理属性" : "Edit properties"}
          closeLabel={zh ? "关闭" : "Close"}
          dirty={changed.size > 0 || removed.size > 0}
          pending={pending}
          onClose={() => void close()}
          actions={
            <>
              <button
                className="secondary-button"
                disabled={pending}
                onClick={() => void close()}
              >
                {zh ? "取消" : "Cancel"}
              </button>
              <button
                className="primary-button"
                disabled={pending || (!changed.size && !removed.size)}
                onClick={() => void save()}
              >
                {pending ? (zh ? "保存中…" : "Saving…") : zh ? "保存" : "Save"}
              </button>
            </>
          }
        >
          <div className="cert-form">
            <p className="muted">
              {zh
                ? "“移除覆盖值”与清空为显式空值是两个动作：前者删除注解并恢复旧标签／观察值回退，后者阻断回退。"
                : '"Remove override" and clearing to an explicit empty value are distinct: the former deletes the annotation and restores legacy/observed fallback; the latter stops fallback.'}
            </p>
            {managementFields.map((field) => {
              const label = zh ? field.zh : field.en;
              const overridden = managementOverridePresent(editing, field.key);
              const isRemoved = removed.has(field.key);
              return (
                <div className="management-property-field" key={field.key}>
                  <label>
                    {label}
                    <input
                      value={draft[field.key] ?? ""}
                      disabled={pending || isRemoved}
                      onChange={(event) =>
                        update(field.key, event.target.value)
                      }
                    />
                  </label>
                  {overridden && (
                    <button
                      type="button"
                      className="plain-button remove-override-button"
                      disabled={pending || isRemoved}
                      onClick={() => void removeOverride(field.key, label)}
                    >
                      {isRemoved
                        ? zh
                          ? "将移除覆盖值"
                          : "Override will be removed"
                        : zh
                          ? "移除覆盖值"
                          : "Remove override"}
                    </button>
                  )}
                </div>
              );
            })}
            {resolution.error && (
              <p className="cert-error" role="alert">
                {zh
                  ? "当前分类包含非法值；保存时只会按选择写入规范布尔注解，不会自动修复其他字段。"
                  : "Current categories contain an invalid value; saving writes only canonical booleans for this selection and does not repair other fields."}
              </p>
            )}
            <fieldset disabled={pending}>
              <legend>{zh ? "节点分类" : "Categories"}</legend>
              {categoryFields.map((category) => (
                <label className="enrollment-ack" key={category}>
                  <input
                    type="checkbox"
                    checked={
                      draft[`rlark.io/node-category-${category}`] === "true"
                    }
                    onChange={(event) => {
                      // A category selection is one field: write all canonical booleans without cleaning legacy data.
                      for (const item of categoryFields)
                        update(
                          `rlark.io/node-category-${item}`,
                          item === category
                            ? String(event.target.checked)
                            : draft[`rlark.io/node-category-${item}`],
                        );
                    }}
                  />
                  {categoryLabels[category][zh ? "zh" : "en"]}
                </label>
              ))}
            </fieldset>
          </div>
          {error && (
            <p className="cert-error" role="alert">
              {error}
            </p>
          )}
        </NodeEditorDialog>
      )}
      {confirmDialog}
    </section>
  );
}

type MetadataKind = "labels" | "annotations";
type MetadataAction = "once" | "maintain" | "release" | "delete";

const formatObservedAt = (value: string | undefined, zh: boolean) => {
  if (!value) return "—";
  const parsed = Date.parse(value);
  if (!Number.isFinite(parsed) || parsed <= 0) return "—";
  return new Date(parsed).toLocaleString(zh ? "zh-CN" : "en-US");
};

function MetadataFeedbackSummary({
  node,
  kind,
  feedback,
  zh,
}: {
  node: CRDNode;
  kind: MetadataKind;
  feedback: MetadataFeedback | undefined;
  zh: boolean;
}) {
  const kindLabel = zh
    ? kind === "labels"
      ? "标签反馈"
      : "注解反馈"
    : kind === "labels"
      ? "Label feedback"
      : "Annotation feedback";
  const status = metadataFeedbackStatus(node, kind, feedback);
  if (!feedback)
    return (
      <div className="metadata-feedback" role="status">
        <strong>{kindLabel}</strong>
        <span>{zh ? "尚未收到反馈" : "No feedback reported"}</span> ·{" "}
        <span>{feedbackReasonLabel("missing-feedback", zh)}</span>
      </div>
    );
  const current = status.current;
  return (
    <div
      className={`metadata-feedback${current ? " current" : " stale"}`}
      role="status"
    >
      <strong>{kindLabel}</strong>{" "}
      <span title={feedback.state}>
        {metadataStateLabel(feedback.state, zh)}
      </span>
      <span className={`metadata-freshness${current ? " current" : " stale"}`}>
        {current
          ? zh
            ? "当前"
            : "Current"
          : zh
            ? "过期/未确认"
            : "Stale/unconfirmed"}
      </span>
      <span>
        {zh ? "观察时间" : "Observed"}:{" "}
        {formatObservedAt(feedback.observedAt, zh)}
      </span>
      {!current && (
        <span className="metadata-freshness-reason">
          {" "}
          · {feedbackReasonLabel(status.reason, zh)}
        </span>
      )}
      {feedback.reason && <span> · {feedback.reason}</span>}
      {feedback.message && <span> · {feedback.message}</span>}
      <small>
        {zh ? "期望 revision" : "Desired revision"}:{" "}
        {status.desiredRevision.slice(0, 12)}
        {feedback.desiredRevision ? (
          <>
            {" "}
            · {zh ? "反馈 revision" : "Reported revision"}:{" "}
            {feedback.desiredRevision.slice(0, 12)}
          </>
        ) : null}
        {feedback.appliedRevision ? (
          <>
            {" "}
            · {zh ? "已应用 revision" : "Applied revision"}:{" "}
            {feedback.appliedRevision.slice(0, 12)}
          </>
        ) : null}
      </small>
    </div>
  );
}

export function NodeDataPlaneMetadata({
  node,
  zh,
  onSaved,
}: {
  node: CRDNode;
  zh: boolean;
  onSaved: () => void;
}) {
  const { confirm: ask, confirmDialog } = useConfirm(zh);
  const [kind, setKind] = useState<MetadataKind>("labels");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [edit, setEdit] = useState<{
    snapshot: CRDNode;
    key: string;
    value: string;
    action: MetadataAction;
    newKey: boolean;
    kind: MetadataKind;
  }>();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [needsRecheck, setNeedsRecheck] = useState(false);
  const [rechecking, setRechecking] = useState(false);
  const [recheckResult, setRecheckResult] = useState("");
  const desired =
    (kind === "labels" ? node.spec.nodeLabels : node.spec.nodeAnnotations) ??
    {};
  const observed =
    (kind === "labels"
      ? node.status?.observedNodeLabels
      : node.status?.observedNodeAnnotations) ?? {};
  const service =
    node.spec.runtime?.type === "Docker" || node.spec.runtime?.type === "Raw";
  const keys = [...new Set([...Object.keys(desired), ...Object.keys(observed)])]
    .filter(
      (key) =>
        key.includes(query) ||
        desired[key]?.includes(query) ||
        observed[key]?.includes(query),
    )
    .sort();
  const pages = Math.max(1, Math.ceil(keys.length / pageSize));
  const currentPage = Math.min(page, pages);
  const pageKeys = keys.slice(
    (currentPage - 1) * pageSize,
    currentPage * pageSize,
  );
  const start = (key: string, action: MetadataAction, newKey = false) => {
    setError("");
    setNeedsRecheck(false);
    setRecheckResult("");
    setEdit({
      snapshot: node,
      key,
      value: desired[key] ?? observed[key] ?? "",
      action,
      newKey,
      kind,
    });
  };
  const close = async () => {
    if (pending || rechecking) return;
    if (
      await ask({
        message: needsRecheck
          ? zh
            ? "上次写入结果尚未确认。关闭将放弃草稿与不确定警告，确认关闭？"
            : "The previous write result is unconfirmed. Closing discards the draft and uncertainty warning. Close anyway?"
          : zh
            ? "关闭编辑面板并放弃未提交内容？"
            : "Close and discard unsubmitted changes?",
        confirmLabel: zh ? "关闭并放弃" : "Close and discard",
        danger: true,
      })
    ) {
      setEdit(undefined);
      setNeedsRecheck(false);
      setRecheckResult("");
    }
  };
  const save = async () => {
    if (!edit || pending || rechecking || needsRecheck) return;
    let phase: "validate" | "preflight" | "write" = "validate";
    setPending(true);
    setError("");
    setRecheckResult("");
    try {
      if (
        !edit.key ||
        edit.key !== edit.key.trim() ||
        reservedMetadataKey(edit.key)
      )
        throw new Error(
          zh ? "键为空、无效或受保护。" : "Key is empty, invalid or reserved.",
        );
      phase = "preflight";
      const targetName = edit.snapshot.metadata.name;
      const targetNamespace = edit.snapshot.metadata.namespace;
      const current = await nodesApi.get(targetName, {
        namespace: targetNamespace,
      });
      assertSameNode(edit.snapshot, current);
      const field = edit.kind === "labels" ? "nodeLabels" : "nodeAnnotations";
      if (!sameStringMap(current.spec[field], edit.snapshot.spec[field]))
        throw new Error(
          zh
            ? "维护意图已变化，请取消并刷新后再编辑。"
            : "Desired metadata changed; cancel and refresh before editing.",
        );
      const held = Object.hasOwn(current.spec[field] ?? {}, edit.key);
      if (
        edit.newKey &&
        (held ||
          Object.hasOwn(
            (edit.kind === "labels"
              ? current.status?.observedNodeLabels
              : current.status?.observedNodeAnnotations) ?? {},
            edit.key,
          ))
      ) {
        throw new Error(
          zh
            ? "此键已存在，请关闭并从对应行编辑。"
            : "Key already exists; close and edit its row.",
        );
      }
      if (edit.action === "once" || edit.action === "delete") {
        const currentService =
          current.spec.runtime?.type === "Docker" ||
          current.spec.runtime?.type === "Raw";
        if (currentService || held)
          throw new Error(
            zh
              ? "此节点或维护中的键不支持单次编辑。"
              : "One-shot edits are unavailable for this node or a maintained key.",
          );
        const patch = {
          [edit.key]: edit.action === "delete" ? null : edit.value,
        };
        phase = "write";
        if (edit.kind === "labels")
          await nodesApi.patchLabels(targetName, patch, targetNamespace);
        else
          await nodesApi.patchAnnotations(targetName, patch, targetNamespace);
      } else {
        phase = "write";
        await nodesApi.patch(
          targetName,
          {
            metadata: {
              uid: current.metadata.uid,
              resourceVersion: current.metadata.resourceVersion,
            },
            spec: {
              [field]: {
                [edit.key]: edit.action === "release" ? null : edit.value,
              },
            },
          },
          targetNamespace,
        );
      }
      setEdit(undefined);
      setNeedsRecheck(false);
      setRecheckResult("");
      onSaved();
    } catch (e) {
      const message = e instanceof Error ? e.message : String(e);
      const definiteRejection =
        e instanceof ApiError &&
        e.status >= 400 &&
        e.status < 500 &&
        e.status !== 409;
      // Local validation and preflight reads never sent a write. Only a
      // failed write call can have an unconfirmed effect.
      const uncertain = phase === "write" && !definiteRejection;
      setError(message);
      setNeedsRecheck(uncertain);
      if (uncertain)
        setRecheckResult(
          zh
            ? "未自动重试。请先“重新读取并核对”，确认后再由你显式提交。"
            : "Not retried automatically. Re-read and verify first, then explicitly submit again.",
        );
    } finally {
      setPending(false);
    }
  };
  const verifyAfterFailure = async () => {
    if (!edit || rechecking || pending) return;
    setRechecking(true);
    try {
      const current = await nodesApi.get(edit.snapshot.metadata.name, {
        namespace: edit.snapshot.metadata.namespace,
      });
      assertSameNode(edit.snapshot, current);
      const field = edit.kind === "labels" ? "nodeLabels" : "nodeAnnotations";
      const currentDesired = current.spec[field] ?? {};
      const currentObserved =
        (edit.kind === "labels"
          ? current.status?.observedNodeLabels
          : current.status?.observedNodeAnnotations) ?? {};
      if (edit.action === "maintain") {
        const applied =
          Object.hasOwn(currentDesired, edit.key) &&
          currentDesired[edit.key] === edit.value;
        if (applied) {
          setEdit(undefined);
          setNeedsRecheck(false);
          setRecheckResult("");
          onSaved();
          return;
        }
        setEdit((previous) =>
          previous ? { ...previous, snapshot: current } : previous,
        );
        setRecheckResult(
          zh
            ? "重新读取完成：当前 Spec 尚未包含期望值，可按需显式提交。"
            : "Re-read complete: current Spec does not contain the desired value yet; explicitly submit again if needed.",
        );
      } else if (edit.action === "release") {
        const applied = !Object.hasOwn(currentDesired, edit.key);
        if (applied) {
          setEdit(undefined);
          setNeedsRecheck(false);
          setRecheckResult("");
          onSaved();
          return;
        }
        setEdit((previous) =>
          previous ? { ...previous, snapshot: current } : previous,
        );
        setRecheckResult(
          zh
            ? "重新读取完成：当前 Spec 仍包含此键，可按需显式提交。"
            : "Re-read complete: current Spec still contains this key; explicitly submit again if needed.",
        );
      } else {
        setEdit((previous) =>
          previous ? { ...previous, snapshot: current } : previous,
        );
        setRecheckResult(
          zh
            ? `已重新读取管理面 Node，当前观察值：${
                Object.hasOwn(currentObserved, edit.key)
                  ? currentObserved[edit.key] === ""
                    ? '""'
                    : currentObserved[edit.key]
                  : "未观察到"
              }。原生 Kubernetes 元数据与观察可能滞后，请单独核对后再显式提交。`
            : `Re-read management Node; current observed value: ${
                Object.hasOwn(currentObserved, edit.key)
                  ? currentObserved[edit.key] === ""
                    ? '""'
                    : currentObserved[edit.key]
                  : "not observed"
              }. Native Kubernetes metadata and observation may lag; verify it separately before explicitly submitting again.`,
        );
      }
      setNeedsRecheck(false);
    } catch (e) {
      setRecheckResult(e instanceof Error ? e.message : String(e));
      setNeedsRecheck(true);
    } finally {
      setRechecking(false);
    }
  };
  return (
    <section className="panel node-properties-panel">
      <div className="enrollment-text-head">
        <div>
          <span className="eyebrow">
            {zh ? "数据面意图" : "Data-plane intent"}
          </span>
          <h3>{zh ? "数据面元数据" : "Data-plane metadata"}</h3>
        </div>
        <select
          aria-label={zh ? "元数据类型" : "Metadata type"}
          value={kind}
          onChange={(event) => {
            setKind(event.target.value as MetadataKind);
            setPage(1);
          }}
        >
          <option value="labels">{zh ? "标签" : "Labels"}</option>
          <option value="annotations">{zh ? "注解" : "Annotations"}</option>
        </select>
        <button
          className="primary-button"
          disabled={!node.metadata.uid}
          onClick={() => start("", "maintain", true)}
        >
          {zh ? "添加维护项" : "Add maintained key"}
        </button>
      </div>
      <p className="muted">
        {zh
          ? "持续维护保存 Spec 意图；单次编辑只修改原生 Kubernetes 元数据。取消维护请求释放已归属的键，不等同于保留当前数据面值。系统键只读，不能自动接管冲突。"
          : "Continuous maintenance saves Spec intent; one-shot edits change native Kubernetes metadata only. Releasing maintenance requests cleanup of owned keys, not preservation of current values. Reserved keys are read-only; conflicts are not automatically adopted."}
      </p>
      <p className="muted node-metadata-warning">
        {zh
          ? "不要在此保存凭据、私钥或其他秘密；注解不会被当作 Secret 保护。"
          : "Do not store credentials, private keys, or other secrets here; annotations are not protected as Secrets."}
      </p>
      {service && (
        <p className="muted node-metadata-runtime-note">
          {zh
            ? "Docker / Raw 的观察值来自 Agent 私有节点元数据，不是容器或进程的 labels/annotations。"
            : "For Docker / Raw, observed values come from the Agent's private node metadata, not container or process labels/annotations."}
        </p>
      )}
      <label className="credential-search node-metadata-search">
        <Search size={16} />
        <input
          aria-label={zh ? "搜索键或值" : "Search key or value"}
          placeholder={zh ? "搜索键或值" : "Search key or value"}
          value={query}
          onChange={(event) => {
            setQuery(event.target.value);
            setPage(1);
          }}
        />
      </label>
      <div className="metadata-feedback-grid">
        <MetadataFeedbackSummary
          node={node}
          kind="labels"
          feedback={node.status?.nodeLabelsStatus}
          zh={zh}
        />
        <MetadataFeedbackSummary
          node={node}
          kind="annotations"
          feedback={node.status?.nodeAnnotationsStatus}
          zh={zh}
        />
      </div>
      <div className="credential-table-wrap">
        <table className="node-metadata-table">
          <thead>
            <tr>
              {[
                zh ? "键" : "Key",
                zh ? "期望值" : "Desired",
                zh ? "观察值" : "Observed",
                zh ? "来源" : "Source",
                zh ? "操作" : "Actions",
              ].map((label) => (
                <th key={label}>{label}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {pageKeys.map((key) => {
              const held = Object.hasOwn(desired, key),
                reserved = reservedMetadataKey(key);
              return (
                <tr key={key}>
                  <td>
                    <code>{key}</code>
                  </td>
                  <td>
                    {held ? (desired[key] === "" ? '""' : desired[key]) : "—"}
                  </td>
                  <td>
                    {Object.hasOwn(observed, key)
                      ? observed[key] === ""
                        ? '""'
                        : observed[key]
                      : zh
                        ? "未观察到"
                        : "Not observed"}
                  </td>
                  <td>
                    {reserved
                      ? zh
                        ? "系统只读"
                        : "Reserved"
                      : held
                        ? zh
                          ? "持续维护"
                          : "Maintained"
                        : zh
                          ? "外部观察"
                          : "External"}
                  </td>
                  <td>
                    {!reserved && (
                      <div className="row-actions">
                        <button
                          className="plain-button"
                          disabled={!node.metadata.uid}
                          onClick={() => start(key, "maintain")}
                        >
                          {held
                            ? zh
                              ? "编辑维护值"
                              : "Edit intent"
                            : zh
                              ? "转为持续维护"
                              : "Maintain"}
                        </button>
                        {held ? (
                          <button
                            className="plain-button"
                            disabled={!node.metadata.uid}
                            onClick={() => start(key, "release")}
                          >
                            {zh ? "取消维护" : "Release"}
                          </button>
                        ) : null}
                        <button
                          className="plain-button"
                          disabled={service || held || !node.metadata.uid}
                          title={
                            service
                              ? zh
                                ? "此运行时不支持单次元数据编辑，请使用持续维护"
                                : "One-shot metadata editing is unavailable; use continuous maintenance"
                              : held
                                ? zh
                                  ? "此键由持续维护管理，请编辑维护值"
                                  : "This key is maintained; edit its intent"
                                : undefined
                          }
                          aria-describedby={
                            service
                              ? `one-shot-labels-reason-${kind}`
                              : undefined
                          }
                          onClick={() => start(key, "once")}
                        >
                          {zh ? "单次编辑" : "One-shot edit"}
                        </button>
                        <button
                          className="plain-button"
                          disabled={service || held || !node.metadata.uid}
                          title={
                            service
                              ? zh
                                ? "此运行时不支持单次删除"
                                : "One-shot deletion is unavailable"
                              : held
                                ? zh
                                  ? "请使用取消维护释放此键"
                                  : "Release maintenance for this key"
                                : undefined
                          }
                          aria-describedby={
                            service
                              ? `one-shot-labels-reason-${kind}`
                              : undefined
                          }
                          onClick={() => start(key, "delete")}
                        >
                          {zh ? "删除" : "Delete"}
                        </button>
                      </div>
                    )}
                  </td>
                </tr>
              );
            })}
            {!keys.length && (
              <tr>
                <td colSpan={5}>
                  {zh ? "没有匹配的元数据" : "No matching metadata"}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      {service && (
        <p
          id={`one-shot-labels-reason-${kind}`}
          className="credential-capability-note"
        >
          {zh
            ? "Docker / Raw 节点仅支持持续维护，单次编辑与删除按钮已禁用；禁用按钮不会发送请求。"
            : "Docker / Raw nodes support continuous maintenance only; one-shot edit and delete are disabled and send no request."}
        </p>
      )}
      <Pagination
        page={currentPage}
        pageSize={pageSize}
        total={keys.length}
        onPageChange={setPage}
        onPageSizeChange={(size) => {
          setPageSize(size);
          setPage(1);
        }}
        zh={zh}
      />
      {edit && (
        <NodeEditorDialog
          title={zh ? "编辑数据面元数据" : "Edit data-plane metadata"}
          closeLabel={zh ? "关闭" : "Close"}
          dirty
          pending={pending || rechecking}
          onClose={() => void close()}
          actions={
            <>
              <button
                className="secondary-button"
                onClick={() => void close()}
                disabled={pending || rechecking}
              >
                {zh ? "取消" : "Cancel"}
              </button>
              <button
                className="primary-button"
                onClick={() => void save()}
                disabled={pending || rechecking || needsRecheck}
              >
                {pending
                  ? zh
                    ? "提交中…"
                    : "Submitting…"
                  : needsRecheck
                    ? zh
                      ? "需先重新读取核对"
                      : "Re-read and verify first"
                    : zh
                      ? "确认提交"
                      : "Submit"}
              </button>
            </>
          }
        >
          <div className="cert-form">
            <label>
              {zh ? "键" : "Key"}
              <input
                value={edit.key}
                disabled={!edit.newKey || pending || rechecking}
                onChange={(event) =>
                  setEdit({ ...edit, key: event.target.value })
                }
              />
            </label>
            {(edit.action === "maintain" || edit.action === "once") && (
              <label>
                {zh
                  ? "值（空字符串保留键）"
                  : "Value (empty string retains the key)"}
                <input
                  disabled={pending || rechecking}
                  value={edit.value}
                  onChange={(event) =>
                    setEdit({ ...edit, value: event.target.value })
                  }
                />
              </label>
            )}
          </div>
          <p>
            {edit.action === "release"
              ? zh
                ? "将移除 Spec 意图，并由 Agent 释放它确认拥有的键；观察结果可能滞后。"
                : "Remove Spec intent and request Agent cleanup of keys it owns; observation may lag."
              : edit.action === "delete"
                ? zh
                  ? "仅删除原生 Kubernetes 的此键，不修改持续维护意图。"
                  : "Delete this native Kubernetes key only, without changing maintained intent."
                : zh
                  ? "提交成功不代表观察值已同步。冲突时检查归属，不强制接管。"
                  : "Submission does not mean observation is synchronized. Inspect ownership on conflict; do not force adoption."}
          </p>
          {error && (
            <p className="cert-error" role="alert">
              {error}
            </p>
          )}
          {error && needsRecheck && (
            <div className="metadata-recheck" role="alert">
              <p>
                {zh
                  ? "写入结果不确定，可能是超时、网络中断、5xx 或并发冲突。不会自动重试。请重新读取当前 Node 核对已提交键，再决定是否显式提交。"
                  : "The write result is unconfirmed (timeout, network failure, 5xx or concurrency conflict). Nothing is retried automatically. Re-read the current Node to verify the submitted key before explicitly submitting again."}
              </p>
              <button
                type="button"
                className="secondary-button"
                disabled={rechecking || pending}
                onClick={() => void verifyAfterFailure()}
              >
                {rechecking
                  ? zh
                    ? "重新读取中…"
                    : "Re-reading…"
                  : zh
                    ? "重新读取并核对"
                    : "Re-read and verify"}
              </button>
            </div>
          )}
          {recheckResult && (
            <p className="muted metadata-recheck-result" role="status">
              {recheckResult}
            </p>
          )}
        </NodeEditorDialog>
      )}
      {confirmDialog}
    </section>
  );
}
