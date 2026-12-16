# Kubernetes Environment Handlers

> 本文为英文 [README.md](README.md) 的中文镜像；若有歧义，以英文版为准。

本包包含以 Runtime 特定方式交付、满足可移植 Workload 需求的 Kubernetes Environment Handler。其服务的设计契约记录在 [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../../docs/developer-guide/runtime-provider.md)。

## Scope

Workload Adapter 以可移植的术语声明 workload 需要*什么*，并给出精确的 Pod 模板变更目标。Handler 决定该需求在 Kubernetes 上*如何*满足：产生额外的期望对象，并在声明的目标处变更 Pod 模板。

Handler 只返回声明与变更。它们从不执行 Runtime CRUD，也从不写 Task Status。

## Package map

| Handler | 需求 | 交付方式 |
| --- | --- | --- |
| Network | 跨 Domain 连通性 | 注入网络 sidecar、所需卷与环境变量；选择 DNS 策略。跨 Domain 网络注入集中在这里，而不是在 Workload Adapter 中 |
| SSH | Workload 声明的 SSH 访问 | 为声明的 SSH 需求拥有 Secret 交付与 Pod 模板挂载 |
| TensorBoard | 可观测性 sidecar | 当 Task 请求时追加 TensorBoard sidecar 容器 |
| Shared memory | `/dev/shm` 大小 | 添加或调整共享内存卷 |

## Interactions and contracts

### 绑定路径

Environment 绑定发生在每条可能创建或更新 Workload 的装配路径上，包括 Create、Update 与 Ensure 路径。

### 受信镜像来源

Handler 以在 Agent 启动时固定的类型化装配输入消费受信镜像与已解析的原生 sidecar 能力。TensorBoard sidecar 镜像来自 `--tensorboard-image` 提供的类型化受信装配输入；Handler 不读取环境变量，也不包含内置镜像默认值。

### 共享职责边界

Workload 级转换（模板变更、workload 身份、镜像拉取 secret、PVC 引用、Ray 资源）在渲染期望 Kubernetes 对象之前的 Workload 编译阶段应用一次。Environment Handler 随后通过声明的变更目标对渲染后的 Pod 模板操作。两层不重复彼此的变更。

## Key mechanisms

### 受信注入顺序

受信注入不得被 Task 输入绕过或重排：Handler 拥有的 sidecar、卷与环境变量在 workload 渲染之后应用，Task 无法预先植入等价条目来取得优先级。这些条目只能来自 Handler。

## Design choices

不安全的 Task 特权由显式选择启用的环境开关（`RLARK_ENABLE_UNSAFE_TASK_PRIVILEGES`）控制。开关未设置时，Task 请求的特权设置不会被应用。该开关是运维级逃生口，不是按 Task 的 API 字段。

## Failure and recovery

绑定失败是不可重试的拒绝；它在任何 Provider 写入之前中止，因此 Runtime 不会观察到部分绑定的对象。Build 在 RBAC preflight 之前拒绝为空或空白的受信镜像。

## Dependency direction

```text
Workload Adapter ──► portable requirements + exact PodTemplate mutation targets
                              │
                              ▼
               Environment Handler (this package)
                              │
                              ├──► extra desired objects (for example SSH Secret)
                              └──► PodTemplate mutations at declared targets
                                              │
                                              ▼
                              Kubernetes Runtime Provider Apply
```

Handler 依赖 Runtime 中立的 environment 契约与 Kubernetes API 类型。Workload Adapter 不依赖 Handler，Handler 也不依赖 Adapter。

## Adding or changing an implementation

新 Handler 必须在装配构建之前注册到共享实现注册表，必须以可移植方式声明其需求名称以便非 Kubernetes Runtime 可用不同方式满足，并且必须幂等：对同一 Workload 绑定两次必须产生字节级相同的期望对象与变更。

在 `apps/rlark` 下验证改动：

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/environment/...
```
