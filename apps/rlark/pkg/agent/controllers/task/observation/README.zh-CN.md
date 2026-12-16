# Scoped Task Observation

> 本文为英文 [README.md](README.md) 的中文镜像；若有歧义，以英文版为准。

本包实现 Agent 侧 Task 执行的 observation 平面：作用域化的 informer source、push reconciler、trigger 提示，以及 owner-chain profile 注册表。其服务的设计契约记录在 [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../docs/developer-guide/runtime-provider.md)。

## Scope

Observation 是调和加速器，不是事实来源。上报状态总是在调和期间根据当前 Runtime 与 Task 状态重新推导。

本包不执行 Runtime CRUD，不写 Task Spec，也从不请求 root `/status` 写权限。

## Package map

| 区域 | 职责 |
| --- | --- |
| Scope | 一个 Runtime ID、一个本地 workload 命名空间、一个管理面 Task 命名空间。受信的装配输入，从不由远端 Adapter metadata 提供 |
| Sources | 对声明的 root GVK（可选加 Pod）做命名空间作用域的 LIST/WATCH |
| Owner-chain profiles | 将观察到的子对象映射回其 workload root |
| Push reconcilers | 由观察事件驱动的快速状态上报 |
| Trigger hints | 促使 Coordinator 更早调和 |

## Interactions and contracts

### Observation 注册契约

Adapter 通过 `Info().Observations` 宣告其 observation 契约。每个条目命名一个 root GVK、一个可选的 owner-chain profile，以及是否需要 Pod observation。映射与 profile 解析、`SelfSubjectAccessReview` preflight、运维方提供 RBAC 的要求，以及 manager 启动前的构建顺序都归装配所有；参见[父包](../README.zh-CN.md)。中间对象直接读取而不缓存。

### 命名空间隔离

作用域化缓存与命名空间边界由装配提供的受信 scope 建立；参见[父包](../README.zh-CN.md)。在本包内部，root、Pod、owner 与管理面 Task 的读取都不能越过配置的边界。集群范围的 Node 与 Pod 上报缓存是独立机制，仍保持集群作用域。

## Key mechanisms

### Owner-chain profiles

内置 profile 包括 Deployment carrier 使用的 ReplicaSet owner chain，以及 StatefulSet carrier 使用的 direct profile。profile 必须能从观察到的子对象确定性地解析到恰好一个 workload root；无法解析的链不产生 trigger，而不是猜测 owner。

### 成本过滤器

push 路径应用成本过滤器，使廉价、高频的观察不会产生无界的调和工作。过滤器是吞吐控制，不是正确性边界：被抑制的提示只是推迟了周期 resync 无论如何都会执行的调和。

## Failure and recovery

装配 preflight 期间权限被拒、授权结果不确定、映射错误或 API 失败都会中止 Agent 启动，因此 setup 错误在 manager 启动前就是致命的。启动之后，缓存或 worker 失败会取消整个 observer 组，取消会关闭所有 source。被抑制或丢失的提示由周期 resync 兜底恢复。

## Dependency direction

```text
Adapter Info().Observations ──► mapping + profile resolution ──► access review
                                                                      │
                                                                      ▼
                               namespace-scoped informer sources ──► push reconcilers
                                                                      │
                                                   ┌──────────────────┴───────────────┐
                                                   ▼                                  ▼
                                        Task status reporting                 Coordinator trigger hints
```

Observation 依赖 Adapter metadata 与受信 scope。Coordinator 的正确性不依赖本包。单个 runner 内的 controller 命名与作用域哈希归装配所有；参见[父包](../README.zh-CN.md)。

## Adding or changing an implementation

新的 root GVK 或 profile 必须在 Adapter 的 `Info().Observations` 中声明，必须在装配时可通过 RESTMapper 解析，并且必须被运维方可显式授予的 RBAC 覆盖。注册一个 GVK 并不会使任意 CRD 变得可观察或可执行。

在 `apps/rlark` 下验证改动：

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/observation/...
```
