# 本地开发与调试

## 前置条件

- Go 1.26+
- Node.js 18+
- Docker 和 Docker Compose
- kind（用于本地 Kubernetes 集群）
- jq（用于脚本中的 JSON 处理）

## 快速开始环境

一键 [Quick Start](../quickstart.md) 脚本提供完整的开发环境，包含 Docker Compose（kcp + PostgreSQL）和两个 kind 集群。适用于集成测试，但不是生产部署。

```bash
bash apps/rlark/docs/examples/quickstart.sh
```

如需在项目长期运行的多集群 Kind 拓扑上执行可重复测试，请阅读[端到端测试](e2e-testing.md)。E2E
框架支持配置集群路径、镜像、超时和数据面白名单。

## 构建 Go 组件

构建所有组件：

```bash
make build
```

单独构建各组件：

```bash
# 控制面
go build -o bin/rlark-server ./apps/rlark/cmd/server
go build -o bin/rlark-gateway ./apps/rlark-gateway/cmd/gateway
go build -o bin/rlark-controller-manager ./apps/rlark/cmd/controller-manager

# 数据面
go build -o bin/rlark-agent ./apps/rlark/cmd/agent
go build -o bin/rlark-network-sidecar ./apps/rlark/cmd/network-sidecar

# 工具
go build -o bin/rlarkadm ./apps/rlarkadm/cmd/rlarkadm
go build -o bin/rlarkctl ./apps/rlarkadm/cmd/rlarkctl
```

### Go 依赖同步

使用 `go.work` 和模块文件声明的 Go 版本。修改 Go import 或依赖后，在仓库根目录执行：

```bash
go work sync
make go-tidy
```

检查并提交产生的所有 `go.mod`、`go.sum`、`go.work` 和 `go.work.sum` 变化。
`make go-tidy` 对每个 workspace 模块使用 `GOWORK=off`，任一模块失败就立即停止。
workspace 构建可以使用其他模块提供的依赖；应用 Docker 构建不复制 `go.work`，
因此各应用的依赖文件也必须支持独立构建。例如：

```bash
GOWORK=off CGO_ENABLED=0 go build -C apps/rlark-gateway -mod=readonly -o /tmp/rlark-gateway ./cmd/gateway
```

`make verify-go-modules` 依次执行同步和 tidy，并将依赖文件与 `HEAD` 比较，
包括已暂存的变化和新生成的未跟踪文件。此命令会修改本地依赖文件；文件与提交不一致，
或任一命令失败时，检查失败。`make test-go-modules` 无需下载依赖即可测试这些检查。

## 本地运行组件

Gateway 和管理工具是独立 Go 模块。可以使用 `make -C apps/rlark-gateway build`
和 `make -C apps/rlarkadm build` 单独构建，输出在各 app 的 `bin/` 中。
根目录 `make build` 以及兼容入口 `make -C apps/rlark gateway` / `rlarkadm`
将发布二进制输出到 `apps/rlark/bin/`。升级 worker 可通过
`make -C apps/rlark rlark-upgrade` 构建。镜像二进制使用 `/usr/local/bin/` 路径。
源码职责边界见[应用边界](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/README.md)。

`rlarkctl` 是管理工具 app 中的运维工具，不是面向平台用户的 CLI。
使用 `make -C apps/rlarkadm rlarkctl` 构建；兼容入口
`make -C apps/rlark rlarkctl` 输出到 `apps/rlark/bin/`。默认发布归档和核心镜像不包含它。

镜像构建以仓库根目录为 context。`make docker-build-rlark` 只构建核心镜像；
`make docker-build-rlark-gateway`、
`make docker-build-rlarkadm` 构建管理镜像；`make docker-build-rlark-upgrade` 是构建同一镜像的兼容目标。
将 `build` 替换为 `push` 即为发布入口。镜像选择见[部署指南](../deployment.md)。

### 镜像与发布构建

所有镜像构建以仓库根目录为 Docker context：

| 镜像 | Dockerfile | 内容 |
| --- | --- | --- |
| `rlark` | `apps/rlark/Dockerfile` | Server、Controller Manager、Agent、网络 sidecar、rlark-tools |
| `rlark-gateway` | `apps/rlark-gateway/Dockerfile` | Gateway |
| `rlarkadm` | `apps/rlarkadm/Dockerfile` | rlarkadm、rlarkctl、rlark-upgrade、kubectl |

各 Dockerfile 构建所属应用模块，不提供多应用打包镜像。管理镜像包含目标架构的 kubectl 1.33.1。
管理镜像默认运行 `rlarkadm`，升级 Job 显式运行 `/usr/local/bin/rlark-upgrade`。
已有 worker 镜像引用按原值使用，只要镜像提供此可执行文件即可；新示例使用 `rlarkadm`。
依赖镜像默认入口的旧 Agent 必须先完成[升级迁移流程](../admin-guide/upgrade.md)，才能使用统一镜像。
可复用的 `.github/workflows/docker-image.yml` 负责镜像构建与发布步骤，
`docker-build.yml` 和 `release.yml` 选择这些镜像以及 UI、embodied-runtime。
PR 只构建不发布；标签发布向 `ghcr.io/<小写仓库所有者>/<镜像>:<标签>` 推送 amd64/arm64 镜像，缓存按镜像隔离。
稳定发布同时更新 `latest`，含连字符的预发布标签不更新它。核心、Gateway、管理与升级工作进程的 Docker 构建注入
`VERSION`、`COMMIT` 和 `BUILD_TIME`；标签发布使用标签、提交 SHA 和统一的发布时间戳。
本地 Docker 构建传入对应 Makefile 变量，直接构建 Dockerfile 的默认值为 `dev`、`unknown` 和 `unknown`。
镜像构建通过 `GOPROXY` 与 `GOSUMDB` 构建参数下载 Go 模块（Dockerfile 默认值为
`https://proxy.golang.org,direct` 与 `sum.golang.org`）；Gateway、核心与管理 Makefile 会把
`GOPROXY=... GOSUMDB=...` 覆盖值传入构建。
GitHub Release 保留已有手写标题，优先使用 `CHANGELOG.md` 对应版本章节并提供尽力回退，仅附加二进制归档与校验和。
二进制发布分别构建各应用模块，归档包含 Server、Controller Manager、Gateway、Agent、
网络 sidecar、rlarkadm、rlark-tools，并保留其可执行文件名。Go 单测与 lint 矩阵包含两个独立应用模块。
内部 CI 流水线同样构建核心、Gateway、管理、UI 和 embodied-runtime 镜像。
默认分支手动任务使用 `DEV_VERSION`，标签任务使用 `REL_VERSION`；Go 镜像构建将标签（或开发镜像版本）、
提交 SHA 和流水线创建时间注入二进制。私有共享模板提供镜像仓库与流水线约定，不构建独立 worker 镜像。

### Server

```bash
rlark-server \
  --auto-sign-tls-ca-cert \
  --db-config=apps/rlark/docs/examples/db-config.yaml \
  --kubeconfig=/tmp/rlark/admin.kubeconfig
```

### Gateway

```bash
rlark-gateway \
  --db-config=apps/rlark/docs/examples/db-config.yaml \
  --server-address=https://localhost:8443
```

### Controller Manager

```bash
rlark-controller-manager \
  --server-address=https://localhost:8443 \
  --db-config=apps/rlark/docs/examples/db-config.yaml \
  --leader-election=false \
  --metrics-bind-address=:0 \
  --health-probe-bind-address=:0
```

### Agent

```bash
rlark-agent \
  --mode=cluster --node-startup=embedded \
  --node-name=worker-01 \
  --server-address=https://localhost:8443 \
  --client-cert=/tmp/rlark/agent-certs/cert.pem \
  --client-key=/tmp/rlark/agent-certs/key.pem \
  --ca-cert=/tmp/rlark/agent-certs/ca-cert.pem \
  --image=rlark:latest
```

该示例需要两种角色的 Kubernetes/节点依赖及 socket 权限。仅开发 cluster 时省略 `--node-startup` 和 `--node-name`，external 节点部署仍独立。使用 `rlark-agent check-config` 配合同样的配置参数做无 effect 本地校验，见 [启动文件合同](../reference/configuration.md)。

## Web UI 开发

```bash
cd apps/rlark-ui
npm install
npm run dev
```

UI 默认运行在 `http://localhost:5173`。

### 数据模式

Web UI 使用 `VITE_DATA_MODE` 选择数据源：

| 模式 | 值 | 说明 |
|------|-----|------|
| Mock | `mock`（默认） | 使用模拟数据进行 UI 开发和截图 |
| Backend | `backend` | 连接真实的 Gateway API |

```bash
# 使用模拟数据开发
npm run dev

# 使用真实后端开发
VITE_DATA_MODE=backend npm run dev
```

!!! warning "模拟数据限制"
    模拟数据仅用于 UI 开发和文档截图，不能视为真实资源状态。验证集群、节点、Job、存储或容量时务必使用 backend 模式。

## 测试

### 运行测试

```bash
# 运行所有测试
make test-go

# 运行特定包的测试
go test ./apps/rlark/pkg/... -v
go test ./apps/rlark-gateway/... ./apps/rlarkadm/... -v

# 运行单个测试
go test ./apps/rlark/pkg/... -run TestName -v

# 竞态检测
go test -race ./apps/rlark/pkg/...
```

### API Server 测试（envtest）

`make -C apps/rlark setup-envtest` 安装固定的 `setup-envtest` 工具
（`release-0.24`），并将 Kubernetes **1.34.1** 二进制下载到
`apps/rlark/bin`。`make -C apps/rlark test-envtest` 随后使用已安装资产运行
不带 `-short` 的测试，不会再次查询网络，也不会向现有集群安装资源。

默认直连。普通网络代理可通过 `HTTPS_PROXY` 配置；也可以显式启用可信的
GitHub URL 前缀代理（须同时支持 GitHub raw 与 release 地址）：

```bash
make -C apps/rlark setup-envtest ENVTEST_GH_PROXY=https://your-proxy.example
make -C apps/rlark test-envtest ENVTEST_GH_PROXY=https://your-proxy.example
```

`ENVTEST_GH_PROXY` 默认留空，不内置公共代理，失败时不静默回退到其他来源。
包装工具为索引和其中的 release 下载地址添加前缀，保留 TLS 与原工具的校验。
前缀须为 HTTPS，且不能包含凭据、查询参数或片段。临时改写索引仅通过回环地址
提供，包装工具退出后关闭；已有资产无需联系代理。该选项不代理 `go install`
（工具下载失败时需单独配置 Go/网络代理）。
代理资产准备整体限时五分钟（索引请求 60 秒）；失败返回错误，可再次执行，
不会改变默认下载路径。

仅使用可信代理：代理可见请求地址，并同时提供索引中的校验值与压缩包。
校验能检测损坏，但不能阻止代理同时恶意替换两者。不要关闭 TLS 或校验来绕过
下载错误。也可独立下载二进制，通过 `KUBEBUILDER_ASSETS` 运行指定的 `go test`。

### 代码检查

```bash
# Go 代码检查
make lint-go

# 前端代码检查
make lint-web

# 全部检查
make lint
```

## 调试

### 结构化日志

所有组件通过 `apps/rlark/pkg/log` 中的共享日志器（zap/zapr）输出结构化 JSON。每个进程在启动时记录一次 `component`。使用 `LOG_LEVEL` 提高日志详细程度（例如 `LOG_LEVEL=debug`）；`rlarkadm` 还支持 `--log-level`。

共享日志器在编码前会对凭据类字段脱敏。字段名对应密码、token、secret、API key、credential、authorization 头或 cookie 时，其值会写成 `[REDACTED]`，反射的 map 和 struct 中的同名键同样处理。脱敏基于字段名：不要把密钥拼接到 `msg` 中，也不要放进普通字段的值里。

资源、错误、请求和耗时字段的规范名称定义在[设计原则](design-principles.md)第 17.1 节。请使用这些名称，不要引入组件本地的同义字段。

### Kubernetes Events

Controller Manager 和 Agent 在调和过程中会发出 Kubernetes Events。查看事件：

```bash
kubectl get events --sort-by='.lastTimestamp'
```

### CR 状态转换

监控 CR 状态转换以跟踪调和流程：

```bash
kubectl get job <name> -o yaml | grep -A20 status
kubectl get task <name> -o yaml | grep -A20 status
```

### 常见问题

| 问题 | 排查方向 |
|------|---------|
| Agent 无法连接 | 验证 TLS 证书、Server 地址和网络连通性 |
| Task 未创建 | 检查 Controller Manager 日志，验证 Job namespace 与 Node namespace 匹配 |
| 跨集群网络失败 | 验证 Domain CRD、NodeServer socket 和 SSH 隧道配置 |
| UI 无数据 | 确认 `VITE_DATA_MODE=backend` 且 Gateway 可访问 |
| 数据库连接错误 | 验证 `db-config.yaml` 凭据和 PostgreSQL 运行状态 |

### 前端调试

语言、主题和侧边栏状态存储在浏览器中。列表和详情使用稳定 URL 以支持刷新、分享和后退导航。

```bash
# 清除浏览器状态
localStorage.clear()
```

## 保持生成代码同步

修改 CRD 类型后，需要重新生成 CRD 清单、Go Client、Schema 参考、前端
TypeScript 模型以及 Helm Chart 内置的 CRD 副本：

```bash
# 重新生成全部 CRD 派生产物
make generate

# 重新生成 typed clients、informers 和 listers
make -C api generate-clients
```

始终在 API 和 Web UI 中都测试面向用户的变更。

`make verify-generated` 使用同一套生成器重新生成产物，当签入的 CRD 清单、deepcopy
函数、类型化 Go Client、前端 TypeScript 模型、`apps/rlark/docs/reference/crd.md`
或 `charts/rlark-control-plane/files/crds` 中内置的 CRD 副本与重新生成的结果不一致、
或生成过程产生了未跟踪文件时失败。CI 对每次变更都会执行它，因此推送 API 变更前请先
在本地运行。

前端模型以 `api/config/crd/bases` 中签入的清单为输入，生成到
`apps/rlark-ui/src/generated/rlark`。生成文件需要签入仓库且禁止手工修改。前端代码应通过
`apps/rlark-ui/src/generated/rlark-types.ts` 引用 CRD 接口，并继续将页面/领域视图模型与
wire 类型分开。生成器忠实遵循 `controller-gen` 产生的 CRD OpenAPI Schema，包括展开的
`PodTemplateSpec`、`IntOrString` 和资源 Quantity 等 Kubernetes 类型。

生成器及其运行时包在 `apps/rlark-ui/package.json` 中固定版本，并要求 Node.js 22。仓库
wrapper 直接调用生成器 API，并按文件名排序读取 CRD：

注册新资源类型时，还须更新 `apps/rlark-ui/scripts/generate-crd-models.mjs` 中的
`expectedKinds`。生成器会检查该清单与产物是否一致；UniversalPod 也包含在内，
但这不代表运行时执行已实现。前端生成模型和 Helm chart 的 CRD 副本须与 API
产物一同提交。

```bash
npm ci --prefix apps/rlark-ui
npm run generate:crd-models --prefix apps/rlark-ui
```

### CRD 生成器与固定版本工具链

`controller-gen` 由 `api/Makefile` 中的 `CONTROLLER_TOOLS_VERSION` 固定版本，并以带
版本戳的文件名安装到仓库内被 gitignore 的 `api/bin` 目录。`api/hack/generate-clients.sh`
调用的客户端生成器由该脚本中的 `KUBE_CODEGEN_TAG` 固定版本，并安装到同一目录。需要直接
使用该生成器的脚本，请用 `make -C api controller-gen` 安装，并用
`make -s -C api print-controller-gen` 获取其路径。

不要把 `CONTROLLER_GEN` 指向共享 `GOPATH/bin` 中的生成器。CI 中该目录跨 job、跨项目共享，
其中名为 `controller-gen` 的文件可能是陈旧的、甚至根本无法执行，而 make 仍会认为安装已
完成并跳过安装，最终在生成过程中以退出码 127 失败。安装规则在安装后会执行
`controller-gen --version`，这样不可执行的二进制会在安装阶段就失败。

升级 `CONTROLLER_TOOLS_VERSION` 是一次有意的变更：该版本会写入每个生成的 CRD 清单头部，
因此必须重新生成全部产物，并与版本钉定在同一次提交中一起提交。

### Protobuf 产物与固定版本工具链

`sdks/embodied-runtime-go/gen`、`sdks/embodied-runtime-python/embodied_runtime/gen` 和 `sdks/execution-go/gen` 下的 gRPC 产物是签入仓库的，并且每个生成文件都会在头部写入生成器版本。使用不同版本的 `protoc`、`protoc-gen-go`、`protoc-gen-go-grpc` 或 `grpcio-tools` 生成会重写全部产物，因此整个仓库统一使用一套固定版本的工具链：

- `proto/toolchain.mk` 是 `protoc`、`protoc-gen-go`、`protoc-gen-go-grpc` 和 `buf` 版本的唯一来源，两棵 proto 树（`proto/embodied-runtime` 和 `proto/execution`）都 include 它。
- `sdks/embodied-runtime-python/requirements-dev.txt` 固定 Python 产物所用的 `grpcio-tools` 版本。

不要用 `PATH` 上恰好存在的 `protoc` 生成。先把固定版本的发布包装到被 gitignore 的 `proto/bin` 目录；Go 插件和 `buf` 会自动安装到同一目录，文件名带版本戳：

```bash
# 下载固定版本的 protoc 到 proto/bin
make protoc-install

# 重新生成所有产物
make proto

# 签入的产物与 .proto 源不一致时失败
make verify-proto-generated
```

`make proto` 会先执行 `protoc-check`：当解析到的 `protoc` 自报版本与固定版本不一致时直接失败，因此本机安装的其他版本不可能悄悄重写产物。一旦 `proto/bin/protoc` 存在，它的优先级高于 `PATH`。

如果 `python3` 不是装有固定版本 `grpcio-tools` 的解释器，请把 Python 生成器指向正确的解释器，而不是把该版本装到全局环境：

```bash
python3 -m venv /tmp/rlark-protogen
/tmp/rlark-protogen/bin/pip install --requirement sdks/embodied-runtime-python/requirements-dev.txt
make proto PYTHON=/tmp/rlark-protogen/bin/python
```

!!! warning "给编码智能体的提醒"
    禁止使用未固定版本的 `protoc` 重新生成 protobuf 产物，也禁止为了迁就本机已安装的版本而放宽 `proto/toolchain.mk` 中的版本固定。请执行 `make protoc-install` 把固定版本安装到仓库内的 `proto/bin` 目录，Python 生成器在需要时用 `PYTHON=<解释器>` 覆盖。如果 diff 重写了全部生成文件，那是工具链版本不匹配，而不是真实变更。升级版本固定是一次有意的变更，必须在同一个提交中重新生成所有产物树。

## IDE 推荐

推荐 VS Code 扩展：

- Go
- ESLint
- Prettier
- YAML
