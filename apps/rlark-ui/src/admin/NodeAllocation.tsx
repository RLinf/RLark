import { useEffect, useId, useMemo, useState } from "react";
import { CheckCircle2, CircleAlert, Server } from "lucide-react";
import { AdminTenantFilter } from "../components/AdminTenantFilter";
import { ModalDialog } from "../components/ModalDialog";
import { tenantsApi } from "../backend";
import type { CRDNode } from "../types";
import { successfulNodeNames } from "../utils/nodeBatchMetadata";
import { nodeAvailabilityState } from "../utils/nodeState";
import {
  activeNodeBindings,
  type TenantSummary,
  type UsageBinding,
} from "../utils/tenant";

type Allocation = { tenant: TenantSummary; binding: UsageBinding };

export function useNodeAllocations(enabled: boolean) {
  const [tenants, setTenants] = useState<TenantSummary[]>([]);
  const [allocations, setAllocations] = useState<Allocation[]>([]);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [epoch, setEpoch] = useState(0);
  useEffect(() => {
    if (!enabled) return;
    const signal = new AbortController();
    setLoading(true);
    setError("");
    (async () => {
      const list =
        (await tenantsApi.list(undefined, signal.signal)).items || [];
      const bindings = await Promise.all(
        list.map(async (tenant) => {
          const response = await tenantsApi.bindings(tenant.id, signal.signal);
          return activeNodeBindings(response.items || []).map((binding) => ({
            tenant,
            binding,
          }));
        }),
      );
      if (signal.signal.aborted) return;
      setTenants(list);
      setAllocations(bindings.flat());
    })()
      .catch((e) => {
        if (!signal.signal.aborted) {
          setError(String(e));
          setAllocations([]);
        }
      })
      .finally(() => {
        if (!signal.signal.aborted) setLoading(false);
      });
    return () => signal.abort();
  }, [enabled, epoch]);

  const byNodeName = useMemo(() => {
    const index = new Map<string, Allocation>();
    for (const entry of allocations) {
      if (!index.has(entry.binding.resourceName))
        index.set(entry.binding.resourceName, entry);
    }
    return index;
  }, [allocations]);

  return {
    tenants,
    allocations,
    byNodeName,
    error,
    loading,
    reload: () => setEpoch((n) => n + 1),
  };
}
type AllocationState = ReturnType<typeof useNodeAllocations>;
function AllocationBadge({ assigned, zh }: { assigned: boolean; zh: boolean }) {
  return (
    <span className={`allocation-badge${assigned ? " assigned" : ""}`}>
      {assigned ? (zh ? "已分配" : "Assigned") : zh ? "未分配" : "Unassigned"}
    </span>
  );
}

export function NodeDetailAllocation({
  node,
  zh,
}: {
  node: CRDNode;
  zh: boolean;
}) {
  const state = useNodeAllocations(true);
  const allocations = state.allocations.filter(
    ({ binding }) => binding.resourceName === node.metadata.name,
  );
  const heading = useId();
  return (
    <section className="node-detail-allocation" aria-labelledby={heading}>
      <h3 id={heading}>{zh ? "分配状态" : "Allocation status"}</h3>
      {state.error ? (
        <>
          <span role="alert">{state.error}</span>
          <button
            className="secondary-button"
            type="button"
            onClick={state.reload}
          >
            {zh ? "重试" : "Retry"}
          </button>
        </>
      ) : state.loading ? (
        <span role="status">
          {zh ? "正在读取分配状态…" : "Loading allocation…"}
        </span>
      ) : (
        <>
          <AllocationBadge assigned={allocations.length > 0} zh={zh} />
          {allocations.map(({ tenant, binding }) => (
            <span key={binding.id} className="node-detail-tenant">
              {zh ? "所属租户" : "Tenant"}
              <strong>{tenant.displayName || tenant.id}</strong>
              {tenant.displayName && tenant.displayName !== tenant.id && (
                <small>{tenant.id}</small>
              )}
            </span>
          ))}
        </>
      )}
      {!state.error && !state.loading && (
        <NodeAllocationActions nodes={[node]} state={state} zh={zh} detail />
      )}
    </section>
  );
}

export function NodeAllocationStatus({
  node,
  state,
  zh,
}: {
  node: CRDNode;
  state: AllocationState;
  zh: boolean;
}) {
  if (state.loading || state.error)
    return <span aria-busy={state.loading}>{state.loading ? "…" : "—"}</span>;
  const match = state.byNodeName.get(node.metadata.name);
  return (
    <span className="node-allocation-status">
      <AllocationBadge assigned={!!match} zh={zh} />
      {match && (
        <small title={match.tenant.id}>
          {match.tenant.displayName || match.tenant.id}
        </small>
      )}
    </span>
  );
}

export function NodeAllocationActions({
  nodes,
  state,
  zh,
  batch = false,
  detail = false,
  onCompleted,
}: {
  nodes: CRDNode[];
  state: AllocationState;
  zh: boolean;
  batch?: boolean;
  detail?: boolean;
  onCompleted?: (names: ReadonlySet<string>) => void;
}) {
  const [action, setAction] = useState<"assign" | "release" | null>(null);
  const [tenantID, setTenantID] = useState("");
  const [saving, setSaving] = useState(false);
  const [outcomes, setOutcomes] = useState<{ name: string; error?: string }[]>(
    [],
  );
  const formID = useId();
  const nodeNames = new Set(nodes.map((node) => node.metadata.name));
  const current = state.allocations.filter((a) =>
    nodeNames.has(a.binding.resourceName),
  );
  const assigned = new Set(current.map((a) => a.binding.resourceName));
  const available = nodes.filter(
    (n) =>
      !assigned.has(n.metadata.name) &&
      nodeAvailabilityState(n).kind === "available",
  );
  const ready = !state.loading && !state.error;
  const begin = (next: "assign" | "release") => {
    setAction(next);
    setTenantID("");
    setOutcomes([]);
  };
  const submit = async () => {
    if (!action || saving || !ready || (action === "assign" && !tenantSelected))
      return;
    setSaving(true);
    const operations =
      action === "assign"
        ? available.map((n) => ({
            name: n.metadata.name,
            run: () => tenantsApi.allocateNode(tenantID, n.metadata.name),
          }))
        : current.map((a) => ({
            name: a.binding.resourceName,
            run: () => tenantsApi.releaseBinding(a.tenant.id, a.binding.id),
          }));
    const results = [];
    for (const op of operations) {
      try {
        await op.run();
        results.push({ name: op.name });
      } catch (e) {
        results.push({
          name: op.name,
          error: e instanceof Error ? e.message : String(e),
        });
      }
    }
    setOutcomes(results);
    setSaving(false);
  };

  const close = () => {
    setAction(null);
    if (outcomes.length) {
      onCompleted?.(successfulNodeNames(outcomes));
      state.reload();
    }
  };

  const blocked = !ready || saving;
  const activeTenants = state.tenants.filter(
    (tenant) => tenant.status === "Active",
  );
  const tenantSelected = activeTenants.some((tenant) => tenant.id === tenantID);
  const targets =
    action === "assign"
      ? available.map((node) => ({
          name: node.metadata.name,
          tenant: undefined,
        }))
      : current.map(({ binding, tenant }) => ({
          name: binding.resourceName,
          tenant,
        }));
  const confirmLabel =
    action === "assign"
      ? zh
        ? "确认分配"
        : "Confirm assignment"
      : zh
        ? "确认回收"
        : "Confirm release";
  return (
    <div className="node-allocation-actions">
      {(batch || !current.length) && (
        <button
          type="button"
          className={batch || detail ? "primary-button" : "plain-button"}
          disabled={blocked || !available.length}
          onClick={() => begin("assign")}
        >
          {batch
            ? zh
              ? "批量分配"
              : "Batch assign"
            : detail
              ? zh
                ? "分配节点"
                : "Assign node"
              : zh
                ? "分配"
                : "Assign"}
        </button>
      )}
      {(batch || !!current.length) && (
        <button
          type="button"
          className={batch || detail ? "secondary-button" : "plain-button"}
          disabled={blocked || !current.length}
          onClick={() => begin("release")}
        >
          {batch
            ? zh
              ? "批量回收"
              : "Batch release"
            : detail
              ? zh
                ? "回收节点"
                : "Release node"
              : zh
                ? "回收"
                : "Release"}
        </button>
      )}
      {action && (
        <ModalDialog
          title={
            action === "assign"
              ? zh
                ? "分配节点"
                : "Assign nodes"
              : zh
                ? "回收节点"
                : "Release nodes"
          }
          closeLabel={zh ? "关闭" : "Close"}
          pending={saving}
          onClose={close}
          className="node-allocation-dialog"
          actions={
            <>
              <button
                type="button"
                className="secondary-button"
                disabled={saving}
                onClick={close}
              >
                {outcomes.length
                  ? zh
                    ? "完成"
                    : "Done"
                  : zh
                    ? "取消"
                    : "Cancel"}
              </button>
              {!outcomes.length && (
                <button
                  type="submit"
                  form={formID}
                  className="primary-button"
                  disabled={
                    blocked ||
                    (action === "assign"
                      ? !tenantSelected || !available.length
                      : !current.length)
                  }
                >
                  {confirmLabel}
                </button>
              )}
            </>
          }
        >
          {outcomes.length ? (
            <ul
              className="allocation-target-list allocation-outcomes"
              aria-label={zh ? "执行结果" : "Results"}
              aria-live="polite"
            >
              {outcomes.map(({ name, error }) => (
                <li key={name}>
                  {error === undefined ? (
                    <CheckCircle2
                      className="allocation-success"
                      size={17}
                      aria-hidden="true"
                    />
                  ) : (
                    <CircleAlert
                      className="allocation-error"
                      size={17}
                      aria-hidden="true"
                    />
                  )}
                  <div>
                    <strong>{name}</strong>
                    <small>{error ?? (zh ? "成功" : "Succeeded")}</small>
                  </div>
                </li>
              ))}
            </ul>
          ) : (
            <form
              id={formID}
              className="allocation-form"
              onSubmit={(event) => {
                event.preventDefault();
                void submit();
              }}
            >
              <section aria-labelledby={formID + "-nodes"}>
                <h3 id={formID + "-nodes"}>
                  {action === "assign"
                    ? zh
                      ? "待分配节点"
                      : "Nodes to assign"
                    : zh
                      ? "待回收节点"
                      : "Nodes to release"}{" "}
                  <span>{targets.length}</span>
                </h3>
                <ul className="allocation-target-list">
                  {targets.map(({ name, tenant }) => (
                    <li key={name}>
                      <Server size={17} aria-hidden="true" />
                      <div>
                        <strong>{name}</strong>
                        {tenant && (
                          <small>
                            {[tenant.displayName, tenant.id]
                              .filter(Boolean)
                              .join(" · ")}
                          </small>
                        )}
                      </div>
                    </li>
                  ))}
                </ul>
              </section>
              {action === "assign" && (
                <AdminTenantFilter
                  inForm
                  label={zh ? "分配给租户" : "Assign to tenant"}
                  zh={zh}
                  tenants={activeTenants}
                  value={tenantID}
                  onChange={setTenantID}
                />
              )}
              {action === "release" && (
                <p>
                  {zh
                    ? "回收后，所属租户将无法使用这些节点。请先清理节点上的任务负载。"
                    : "After release, these tenants lose access to the listed nodes. Clear workloads on each node before releasing it."}
                </p>
              )}
            </form>
          )}
        </ModalDialog>
      )}
    </div>
  );
}
