# Addon Catalog

> 本页是内置 Addon 目录（`pkg/addons/catalog`）的实现文档（中文镜像）；英文版 [README.md](./README.md) 为权威版本，若有歧义以英文版为准。

## Scope

本目录是内置的 Addon 目录。每个 addon 是一个子目录，包含一个 `addon.yaml` 元数据文件和一个存放 Go 模板 YAML 文件的 `manifests/` 目录。`pkg/addons/catalog.go` 通过 `//go:embed` 发现并注册每个 `catalog/*/addon.yaml`；新增 addon 不需要修改任何 Go 代码。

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

### parameter fields

| Field | Description |
|------|------|
| `name` | 参数键，在模板中通过 `.Values.<name>` 引用 |
| `displayName` | 在 UI 中展示的名称 |
| `description` | 参数描述 |
| `type` | `string` \| `text` \| `enum` \| `bool` \| `int` |
| `default` | 默认值 |
| `options` | `enum` 类型允许的取值 |
| `required` | 参数是否必填 |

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
3. 在 `manifests/` 下编写 Go 模板 YAML 文件。
4. 重新构建；该 addon 会被自动发现。

在 `apps/rlark` 下执行验证：

```bash
go test ./pkg/addons/...
```
