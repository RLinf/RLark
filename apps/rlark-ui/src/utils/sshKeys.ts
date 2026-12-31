import type { CRDTask } from "../crdModels";

export type SSHUserKey = {
  id?: string;
  ownerId?: string;
  name?: string;
  index?: number;
  user: string;
  public_key: string;
  added_at: string;
};

export type ResolvedSSHKey = {
  publicKey: string;
  owners: Array<{ user: string; index?: number }>;
};

export type SelectableSSHKey = ResolvedSSHKey;

export type SSHKeyDuplicate = "name" | "publicKey" | null;

export function findSSHKeyDuplicate(
  name: string,
  publicKey: string,
  knownKeys: SSHUserKey[],
): SSHKeyDuplicate {
  const normalizedName = name.trim();

  if (hasSSHKeyMaterial(publicKey, knownKeys)) return "publicKey";
  if (knownKeys.some((key) => (key.name ?? key.user).trim() === normalizedName))
    return "name";
  return null;
}

function hasSSHKeyMaterial(publicKey: string, keys: SSHUserKey[]) {
  const material = keyMaterial(publicKey);
  return (
    Boolean(material) &&
    keys.some((key) => keyMaterial(key.public_key) === material)
  );
}

export function sshKeyCreateConflict(reason: string): "publicKey" | "unknown" {
  return reason === "ssh_public_key_registered" ? "publicKey" : "unknown";
}

export function initialJobSSHKeys(
  personal: SSHUserKey[],
  clone?: string,
): string[] {
  if (clone === undefined) return personal.map((k) => k.public_key);
  const selected = new Set(splitSSHPublicKeys(clone).map(keyMaterial));
  return personal
    .filter((k) => selected.has(keyMaterial(k.public_key)))
    .map((k) => k.public_key);
}

export function sshKeyConflictMessage(
  conflict: NonNullable<SSHKeyDuplicate> | "unknown" | "rename",
  zh: boolean,
) {
  switch (conflict) {
    case "name":
      return zh
        ? "你已使用该名称，请更换公钥名称。"
        : "You already have that key name. Choose another name.";
    case "publicKey":
      return zh
        ? "该公钥已在当前租户登记。更改名称或注释无法重复登记，请使用另一把公钥。"
        : "This public key is already registered in this tenant. Changing the name or comment won't help. Use a different key.";
    case "rename":
      return zh
        ? "重命名冲突，请刷新列表并检查你的公钥名称。"
        : "Rename conflict. Refresh the list and check your key names.";
    case "unknown":
      return zh
        ? "登记冲突。请确认你未使用该名称，且当前租户尚未登记这把公钥。"
        : "Registration conflict. Check that the name is unused in your account and the public key is unused in this tenant.";
  }
}

export function keyMaterial(line: string) {
  return line.trim().split(/\s+/, 2).join(" ");
}

export function groupSSHUserKeys(knownKeys: SSHUserKey[]): SelectableSSHKey[] {
  const keysByValue = new Map<string, SelectableSSHKey>();

  for (const key of knownKeys) {
    const publicKey = key.public_key.trim();
    if (!publicKey) continue;
    const label = key.name ?? key.user;
    const existing = keysByValue.get(keyMaterial(publicKey));
    if (existing) {
      existing.owners.push({ user: label, index: key.index });
    } else {
      keysByValue.set(keyMaterial(publicKey), {
        publicKey,
        owners: [{ user: label, index: key.index }],
      });
    }
  }

  return [...keysByValue.values()];
}

export function splitSSHPublicKeys(value?: string): string[] {
  if (!value) return [];

  return value
    .split(/\r?\n/)
    .map((key) => key.trim())
    .filter(Boolean);
}

export function resolveSSHKeyOwners(
  value: string | undefined,
  knownKeys: SSHUserKey[],
): ResolvedSSHKey[] {
  const ownersByKey = new Map(
    groupSSHUserKeys(knownKeys).map(({ publicKey, owners }) => [
      keyMaterial(publicKey),
      owners,
    ]),
  );

  return splitSSHPublicKeys(value).map((publicKey) => ({
    publicKey,
    owners: ownersByKey.get(keyMaterial(publicKey)) ?? [],
  }));
}

/**
 * Splits selected public keys into the ones still registered in SSH key
 * management and the ones whose owner record was removed. A removed record
 * cannot be rendered or deselected in the selection list, so a cloned or
 * edited Job must not carry it forward silently.
 */
export function partitionSelectableSSHPublicKeys(
  selected: string[],
  knownKeys: SSHUserKey[],
): { known: string[]; orphaned: string[] } {
  const registered = new Set(
    groupSSHUserKeys(knownKeys).map(({ publicKey }) => keyMaterial(publicKey)),
  );
  const known: string[] = [];
  const orphaned: string[] = [];

  for (const publicKey of selected) {
    (registered.has(keyMaterial(publicKey)) ? known : orphaned).push(publicKey);
  }

  return { known, orphaned };
}

// The Task's SSH Environment is what the Agent projects into this Worker.
export function workerSSHAccess(
  task: CRDTask | undefined,
  personalKeys: SSHUserKey[],
) {
  const environment = task?.spec?.environments?.find(
    (item) => item.type === "rlinf.io/ssh" && item.version === "v1",
  );
  if (!environment) return undefined;
  const keys: unknown = environment.parameters?.authorizedKeys;
  const port: unknown = environment.parameters?.port || 22;
  if (!Array.isArray(keys) || typeof port !== "number") return undefined;

  // Registration and workload copies of the same key can have different comments.
  const injected = new Set<string>();
  for (const entry of keys) {
    if (typeof entry !== "string") continue;
    for (const line of splitSSHPublicKeys(entry))
      injected.add(keyMaterial(line));
  }
  const ownerId = personalKeys.find(
    (key) => key.ownerId && injected.has(keyMaterial(key.public_key)),
  )?.ownerId;
  return { port, ownerId };
}

// Only interpolated, validated values enter the nested ProxyCommand shell.
export function workerSSHCommand(
  host: string | undefined,
  port: string | undefined,
  tenantID: string,
  podName?: string,
  ownerId?: string,
  workerPort = 2222,
): string {
  const plainHost = (host ?? "").replace(/^\[([a-fA-F0-9:]+)\]$/, "$1");
  if (!/^(?:[a-zA-Z0-9][a-zA-Z0-9.-]*|[a-fA-F0-9:]+)$/.test(plainHost))
    return "";
  if (port && (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535))
    return "";
  if (tenantID && !/^[a-z0-9][a-z0-9.-]*$/.test(tenantID)) return "";
  if (podName && !/^[a-z0-9][a-z0-9.-]*$/.test(podName)) return "";
  if (workerPort !== 22 && workerPort !== 2222) return "";
  if (
    ownerId !== undefined &&
    !/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(ownerId)
  )
    return "";
  const account = ownerId || "${RLARK_SSH_SUBJECT:?Set RLARK_SSH_SUBJECT}";
  const tenant = tenantID || "${RLARK_TENANT_ID:?Set RLARK_TENANT_ID}";
  const target = podName || '"${RLARK_WORKER:?Set RLARK_WORKER}"';
  const proxy = `ssh -l "account:${account}@${tenant}"${port ? ` -p ${port}` : ""} -W %h:%p -- ${plainHost}`;
  return `ssh -o 'ProxyCommand=${proxy}' -p ${workerPort} -- root@${target}`;
}
