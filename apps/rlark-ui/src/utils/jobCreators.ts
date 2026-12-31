import type { Job } from "../data";
import type { TenantMember } from "./tenant";

type Creator = Pick<Job, "tenantID" | "creatorID" | "owner">;

// Keep the selected filter stable across a rename. A legacy name is only
// a display fallback and must never match a directory identity.
export function creatorKey(job: Creator) {
  return JSON.stringify([
    job.tenantID,
    job.creatorID || null,
    job.creatorID ? null : job.owner,
  ]);
}

export function creatorName(job: Creator, names?: ReadonlyMap<string, string>) {
  return names?.get(creatorKey(job)) || job.owner || job.creatorID || "";
}

export function creatorOptions(
  jobs: Creator[],
  names?: ReadonlyMap<string, string>,
) {
  const unique = new Map(jobs.map((job) => [creatorKey(job), job]));
  const counts = new Map<string, number>();
  for (const job of unique.values()) {
    const label = creatorName(job, names);
    counts.set(label, (counts.get(label) || 0) + 1);
  }
  const options: Array<{ value: string; label: string }> = [];
  for (const [value, job] of unique) {
    const label = creatorName(job, names);
    if (!label) continue;
    options.push({
      value,
      label:
        counts.get(label) === 1
          ? label
          : [label, job.tenantID, job.creatorID].filter(Boolean).join(" · "),
    });
  }
  return options.sort((a, b) => a.label.localeCompare(b.label));
}

export async function loadCreatorNames(
  jobs: Creator[],
  members: (
    id: string,
    signal: AbortSignal,
  ) => Promise<{ items?: TenantMember[] }>,
  signal: AbortSignal,
) {
  const wanted = new Map<string, Set<string>>();
  for (const { tenantID, creatorID } of jobs) {
    if (!tenantID || !creatorID) continue;
    if (!wanted.has(tenantID)) wanted.set(tenantID, new Set());
    wanted.get(tenantID)!.add(creatorID);
  }
  const names = new Map<string, string>();
  const tenants = wanted.entries();
  async function load() {
    // The admin list may span many tenants. Limit concurrent directory reads.
    for (const [tenantID, ids] of tenants) {
      if (signal.aborted) return;
      const result = await members(tenantID, signal).catch(() => null);
      if (signal.aborted) return;
      // An inaccessible directory only affects labels in this workspace.
      for (const m of result?.items ?? []) {
        if (
          m.tenantId !== tenantID ||
          !ids.has(m.subjectId) ||
          m.status !== "Active" ||
          !m.username?.trim() ||
          (m.subjectType && m.subjectType !== "User")
        )
          continue;
        names.set(
          creatorKey({ tenantID, creatorID: m.subjectId, owner: "" }),
          m.username,
        );
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(4, wanted.size) }, load));
  return names;
}
