# Kubernetes Process Supervision

> 本文为英文 [README.md](README.md) 的中文镜像；若有歧义，以英文版为准。

本包提供 Runtime 所有的 workload 装配设施，将可移植的 `ProcessDeclaration` 值转换为受监督的容器入口点。其服务的设计契约记录在 [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../../../docs/developer-guide/runtime-provider.md)。

## Scope

工具安装与进程监督是强制性的 Runtime 设施，不是可选的 Workload 特性。Workload Adapter 声明必须运行哪些进程；它不请求 supervisor，也不选择入口点如何构建。

本包不执行 Runtime CRUD、不写 Task Status，也不决定 workload 形态。

## Interactions and contracts

Workload 容器入口点在 Runtime workload 装配期间从受信 RLark tools 镜像重建。这是 Runtime 所有的转换；Adapter 渲染的期望对象不携带 supervisor 命令。

受监督进程保持原有的进程组 SIGTERM 与 SIGKILL 语义。supervisor 在终止信号时终止所有 primary 进程，并将第一个失败 primary 的退出码传播给 Pod。

## Key mechanisms

### 监督模型

supervisor 是静态的 `rlark-tools` 进程，带有固定的声明式监督契约：

- 运行顺序即声明顺序；
- primary 是必需的；auxiliary 是尽力而为的；
- 任一 primary 失败即导致 Pod 失败。

## Design choices

supervisor 不是通用插件宿主，不接受任意由运行时提供的行为。

`kubectl exec` 与 `kubectl logs` 保持可用，因为 supervisor 运行在现有容器边界内并保留标准流；它不插入独立的 shell 会话或日志传输。

## Dependency direction

```text
Workload Adapter ──► []ProcessDeclaration (portable)
                              │
                              ▼
            Kubernetes Runtime workload assembly
                              │
                              ▼
          rlark-tools supervisor entrypoint (container command)
```

声明单向流动。本包不读取 Task API 或 Coordinator 状态。

## Adding or changing an implementation

在 `apps/rlark` 下验证改动：

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/runtime/...
```
