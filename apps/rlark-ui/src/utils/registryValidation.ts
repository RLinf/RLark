import type { ImageRegistryItem } from "../backend";

type RegistryDraft = Pick<
  ImageRegistryItem,
  "name" | "registry" | "username" | "clusterSelection"
> & { password: string };

export function registryCreateErrors(form: RegistryDraft, zh: boolean) {
  const errors: Partial<Record<keyof RegistryDraft, string>> = {};
  if (!form.name.trim()) errors.name = zh ? "请输入名称" : "Enter a name.";
  if (!form.registry.trim())
    errors.registry = zh ? "请输入仓库地址" : "Enter the registry address.";
  if (!form.username.trim())
    errors.username = zh ? "请输入用户名" : "Enter a username.";
  if (!form.password.trim())
    errors.password = zh ? "请输入密码" : "Enter a password.";
  if (
    form.clusterSelection.mode === "Selected" &&
    !form.clusterSelection.clusters.length
  )
    errors.clusterSelection = zh
      ? "请至少选择一个集群"
      : "Select at least one cluster.";
  return errors;
}
