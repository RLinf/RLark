# 贡献指南

请遵循仓库 [`CONTRIBUTING.md`](https://github.com/RLinf/RLark/blob/main/CONTRIBUTING.md)。提交使用 Conventional Commits，并包含 `Signed-off-by`；行为变更应增加测试，面向用户的改动需要同步更新中英文文档。大型架构改动建议先创建 Issue 讨论设计。

## 文档分层

同一事实只保留一处权威表述，其他位置改为链接。每个页面只归属一个层级，下列层级已覆盖全部页面。

- **概览层**（`docs/index.md`、`docs/overview/**`）写项目定位、受支持能力矩阵和成熟度。只写导航与范围，不写契约，不写操作步骤。
- **概念层**（`docs/concepts.md`）写资源与能力的术语体系：每个名词的含义、使用它所必须了解的字段与状态、以及名词之间的关系。按概念逐条组织，不写组件拓扑，不写跨组件数据流，不写可执行命令。
- **架构层**（`docs/architecture.md`）写组件拓扑与组件间契约。每个组件条目只回答五个问题——是什么、做什么、负责到哪里、与谁交互、去哪里细读（包级 README、操作指南或参考文档）——到此为止。不写详细调用时序，不写内部状态机，不写技术方案比较，不写兼容处理，不写逐概念的字段清单，不内联 `*.go` 文件路径，不内联环境变量名语义，不内联端口号，不写单次缺陷的根因。架构图只画组件、资源、责任和交互方向，不出现内部函数名、完整请求载荷、具体端口、退避参数或逐步认证过程。
- **设计原则层**（`docs/developer-guide/design-principles.md`）写新代码必须满足的规则及其动因。编号规则和规则的套用步骤写在这里，组件描述不写在这里。
- **包级 README**（`apps/rlark/pkg/**/README.md`）承载实现细节——机制、具体交互契约、技术取舍、限制和失败恢复行为，统一使用 Scope、Package map、Interactions and contracts、Key mechanisms、Design choices、Failure and recovery、Dependency direction、Adding or changing an implementation（含需验证的测试）这组章节；不适用的章节省略。跨多个包的机制写在能完整拥有该机制的最近共同父包 README 中，子包只描述自己的部分并链接过去。英文 README.md 为权威版本；同目录的中文 `README.zh-CN.md` 写明自身范围并链接英文页，可为概要或全量翻译，但不得描述不同的契约。
- **运维层**（`docs/admin-guide/**`、`docs/deployment.md`）写运维后果以及产生这些后果的操作步骤：运维人员观察什么、决策什么、执行什么、如何恢复。实现机制属于包级 README，本层链接过去而不重述。
- **用户层**（`docs/quickstart.md`、`docs/user-guide/**`）写用户可执行的操作。
- **参考层**（`docs/api/**`、`docs/reference/**`）写供查阅而非通读的契约。权威产物是 `docs/api/swagger.yaml`、生成的 `docs/reference/crd.md` 以及 CLI 与配置表；参考页对其分组并链接，只额外记录这些产物无法表达的契约。
- **贡献者指南层**（`docs/developer-guide/**` 的其余页面）写如何在本地构建、测试、调试和扩展项目。操作步骤写在这里，组件契约不写在这里。

内容归属遵循三条规则：同一段内容同时承担两层职责时应拆分，不整段保留在某一层；对外契约即使很具体也留在对应参考文档中，不下沉到包文档。下沉内容时必须同时完成迁移、原位置精简、入口链接和旧链接处理，且不得丢失限制、兼容性、安全警告和失败恢复说明。各页面须区分当前实现、预览能力、计划能力和目标原则，不使用未经验证的绝对表述。

语言风格使用**状态式语言**，陈述当前行为。禁止变更式语言：不写 MR/PR 编号，不写"corrects previously stale documentation"一类的自述，不写具体测试函数名清单，不写"previously… now…"式对比。

## 分层双语策略

- **用户向文档**（`quickstart.md`、`user-guide/**`、`admin-guide/**`、`api/**`、`index.md`、`overview/**`、`architecture.md`、`concepts.md`）中英文全量对等。
- **开发者深度文档**（`developer-guide/runtime-provider.md`、`developer-guide/api-conventions.md`、`developer-guide/design-principles.md`、`reference/crd.md`）以英文页为权威来源；中文页是概要页，写清该主题的范围、关键结论和能力边界，并链接到英文页。
- 包级 README 以英文 README.md 为权威版本；同目录的中文 `README.zh-CN.md` 写明自身范围并链接英文页，可为概要或全量翻译，但不得描述不同的契约。

## 链接与锚点约定

- 从 docs 树链接到树外文件，使用绝对 URL `https://github.com/RLinf/RLark/blob/main/...`；相对路径会导致 `mkdocs build --strict` 失败。
- 中文页的站内链接不带 fragment：MkDocs 的 slug 生成会丢弃非 ASCII 字符，中文标题生成的锚点不可用。
- 新增的 `docs/**/*.md` 页面必须加入 `apps/rlark/mkdocs.yml` 的 `nav:`，并补上对应的 `nav_translations:` 条目。
- `make check-docs-nav` 在以下三种情况下失败：页面存在但没有任何 `nav:` 条目指向它；`nav:` 条目指向的页面不存在；中文页没有对应的英文页。`mkdocs build --strict` 只覆盖第二种，因此两者都要跑。页面若要豁免 `nav:`，必须在 `hack/check-docs-nav.py` 的 `NAV_EXEMPT_PAGES` 中显式列出并注明理由。
