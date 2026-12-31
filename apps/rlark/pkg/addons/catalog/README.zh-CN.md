# Addon Catalog

> 本页是内置 Addon 目录（`pkg/addons/catalog`）的实现文档（中文镜像）；英文版 [README.md](./README.md) 为权威版本，若有歧义以英文版为准。

## Scope

多数 Addon 继续在 `manifests/` 中维护 Go 模板 YAML。复用 Helm chart 的 Addon 在 `addon.yaml` 中声明 `renderer` 和参数到 values 的映射，直接使用 chart 的 `values.yaml` 默认配置。共用的 `pkg/addons/helm.go` 负责解析、合并、schema 校验和离线渲染，无需为每个 Addon 编写 Go 适配器；不执行 Helm 命令、不创建 release、不下载 chart。

Embodied Runtime 选择 `apps/embodied-runtime/charts/embodied-runtime` 中唯一的 chart。`apps/embodied-runtime/charts` 是仅依赖标准库的独立 Go 资源模块，`all:` embed 包含 `_helpers.tpl`。目录不再维护第二份 values 文件；model、镜像、控制器开关和资源名称直接采用 chart 默认值，用户通过独立参数或高级 Chart values 提供覆盖配置。设备专属行为留在 chart 中：将节点级 `robots`/`macvlans` 简写归一化到 `ros`，根据宿主 macvlan 推导插件 hostPID，且只有 `webhook.enabled` 同时为 true 时才渲染 webhook。

Agent 只消费渲染后的 YAML，不根据具体 Addon 名称或 renderer 分支处理。它注入归属标签、apply 资源、检查普通工作负载 readiness，并用卸载时同一套清理逻辑删除不再需要的资源。每次 reconcile 都通过 Server-Side Apply 提交期望 YAML，固定 field manager 为 `rlark-addon`，不启用 force。只提交期望 YAML 字段，模板不声明 Service 分配值和证书数据等运行时字段；API Server 按资源 schema 合并，不维护 Kind/字段保留白名单。归属标签和 ResourceVersion 前置条件保护更新，并发创建冲突不会被接管。只通过 Kubernetes 迁移工具转移 `rlark-addon` 自身记录的 Update 归属，不迁移无关 manager。旧版或外部 manager 所有的字段发生值冲突时明确报错，需要显式解决，不静默覆盖。本地写入前，Agent 将渲染后的 GVK 持久化到 Addon annotation `rlark.io/addon-resource-kinds`，并保留历次 chart 使用过的类型。清理按记录的 GVK 查询 unstructured 资源，用 Addon 名称和 UID 筛选；chart 新增 Kind 无需增加 Go 清理注册。记录缺失或为空时跳过删除，不推断历史类型，也不使用固定列表兜底。命名空间作用域由 API discovery 获取，不维护 Kind 白名单。新 API 须已安装且可发现；普通 readiness 仍检查 Deployment、DaemonSet、StatefulSet，不解释任意自定义资源的 status。

模板和 chart 默认值的变化通过共用 renderer 生效，不新增 Go 适配器。用户参数覆盖 chart 默认值；内置 Embodied Runtime 条目仅声明四个 UI 开关默认值（false），其他默认值仍来自 chart；values 路径变化或增加 UI 输入项时需要同步目录 YAML 映射。Chart 更新需要重新构建 Agent；Gateway 也内嵌该目录用于参数发现。其他 Addon 保持原有元数据加 manifests 的注册路径。

## Package map

```
catalog/
└── my-addon/
    ├── addon.yaml          # addon metadata and parameter definitions
    └── manifests/          # Go-template YAML files
        ├── deployment.yaml
        └── service.yaml
```

## Interactions and contracts

### addon.yaml fields

| Field | Description |
|------|------|
| `name` | 唯一标识（必须与目录名一致） |
| `displayName` | 在 UI 中展示的名称 |
| `category` | 取值为 `storage` \| `monitoring` \| `device-plugin` \| `network` \| `other` 之一 |
| `version` | 版本字符串 |
| `description` | 功能描述 |
| `icon` | 供 UI 使用的图标标识（例如 `database`/`cpu`/`monitor`/`package`） |
| `parameters` | 可选的可配置参数列表 |
| `renderer` | 可选的 Helm 渲染配置；Go 模板 manifests 不声明此字段 |

### parameter fields

| Field | Description |
|------|------|
| `name` | 参数键，在模板中通过 `.Values.<name>` 引用 |
| `displayName` | 在 UI 中展示的名称 |
| `description` | 参数描述 |
| `type` | UI 输入类型：`string` \| `text` \| `enum` \| `bool` \| `int` |
| `default` | 默认值 |
| `options` | `enum` 类型允许的取值 |
| `required` | 参数是否必填 |
| `valueType` | Helm 解析类型：`string`（默认）、`int`、`bool`、`yaml`（单文档）或 `selector`（`label=value`） |
| `valuesPaths` | 参数写入的 Helm values 路径，每个参数可对应多个路径；renderer 的 `valuesParameter` 除外 |

### Helm renderer

```yaml
renderer:
  type: helm
  chart: embodied-runtime
  releaseName: embodied-runtime
  namespacePath: namespace
  valuesParameter: chartValues
parameters:
  - name: image
    type: string
    valueType: string
    valuesPaths: [devicePlugin.image, webhook.devinitImage]
    required: false
  - name: chartValues
    type: text
    valueType: yaml
    required: false
```

`chart` 选择 `helm.go` 中已注册的资源。`releaseName` 可选，默认使用 Addon CR 名称；`namespacePath` 可选，将渲染命名空间写入 chart values。`valuesParameter` 可选，指定在独立参数之前合并的原生 values YAML 参数。这些渲染和映射字段仅内部使用，不改变 UI 元数据接口。

生效优先级为 chart 默认值、高级 Chart values、独立参数值（未提供时用参数默认值）、`namespacePath`。高级 values 须为单文档 YAML map；map 递归合并，列表整体替换，显式 null 按 Helm 语义处理。Embodied Runtime 不声明其他参数默认值。ROS、Camera、ROS2、Webhook 的可选开关用 enum 展示，仅提供 true 和 false，默认 false，覆盖高级 values 中对应的 enabled 字段。Chart 默认关闭控制器，镜像和设备配置仅在对应控制器启用时生效；Webhook 还须同时配置宿主 macvlan。可选参数为空时保留结构化默认值。路径支持 map 层级和已存在的列表项，例如 `devicePlugin.tolerations.0.key`；列表项须已存在于 chart 默认值或高级 values 中。业务字段形状由 chart 的 `values.schema.json` 校验，原生配置和兼容转换留在 chart/目录中，不放入共用解析器或 Agent。

### Template variables

`manifests/` 下的 YAML 文件使用 Go 模板语法，可用变量如下：

| Variable | Description |
|------|------|
| `.Values.<param>` | 在 `addon.yaml` 中定义的参数值 |
| `.Namespace` | Addon CR 所在的 Namespace（即集群 ID） |
| `.AddonName` | Addon CR 的名称 |
| `.AddonUID` | Addon CR 的 UID |
| `.AddonLabels` | 要注入的标签映射（很少需要手动使用） |

标识标签由 Agent 所有：Agent 会自动向每个渲染出的顶层资源注入 `rlark.io/addon-name` 和 `rlark.io/addon-uid` 标签；模板不要手动添加它们。

### Custom template functions

| Function | Description |
|------|------|
| `splitList sep s` | 按分隔符将字符串拆分为列表 |
| `indent n s` | 将每一行缩进 n 个空格 |

## Dependency direction

目录内容仅是数据。`pkg/addons/catalog.go` 嵌入并解析它；本目录中没有任何内容导入 Go 包。

## Adding or changing an implementation

1. 在 `catalog/` 下创建以 addon 命名的新目录。
2. 编写 `addon.yaml`。
3. 在 `manifests/` 下编写 Go 模板 YAML 文件，或声明 `renderer` 和参数映射。新 chart 只需在 `helm.go` 中注册一次资源；后续目录条目可以复用该注册，不新增 Go 适配器。
4. 重新构建；该 addon 会被自动发现。

在 `apps/rlark` 下执行验证：

```bash
go test ./pkg/addons/...
```
