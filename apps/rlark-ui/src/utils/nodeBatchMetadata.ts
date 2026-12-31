export const NODE_CATEGORY_KEYS = [
  "rlark.io/node-category",
  "rlark.io/node-category-cloud",
  "rlark.io/node-category-edge",
  "rlark.io/node-category-robot",
] as const;

/** A node can have several bindings. Keep it selected if any release failed. */
export function successfulNodeNames(
  results: { name: string; error?: string }[],
): Set<string> {
  const names = new Set(results.map(({ name }) => name));
  for (const result of results) {
    if (result.error !== undefined) names.delete(result.name);
  }
  return names;
}

export function nodeBatchError(
  results: PromiseSettledResult<unknown>[],
  zh: boolean,
): string | undefined {
  const failures = results.filter(
    (result): result is PromiseRejectedResult => result.status === "rejected",
  );
  if (failures.length === 0) return undefined;
  const counts = zh
    ? `${results.length - failures.length} 项成功，${failures.length} 项失败`
    : `${results.length - failures.length} succeeded, ${failures.length} failed`;
  return `${counts}: ${failures.map((result) => String(result.reason)).join("; ")}`;
}

export function getRemovedLabelKeys(
  original: Record<string, string>,
  next: Record<string, string>,
) {
  return Object.keys(original).filter((key) => !(key in next));
}
