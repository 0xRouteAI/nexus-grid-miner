# Nexus Grid 工程宪法

规范版本 **0.2.1**。变更记录见 [ENGINEERING_CHANGELOG.md](docs/ENGINEERING_CHANGELOG.md)。

## 规则层级与任务权限

本文件是本仓所有开发者与 AI Agent 的统一入口。根规则在整个仓库生效。子目录规则只在所属目录内补充更严格的约束。禁止用局部规则覆盖或放宽根规范的禁止事项、审批和权限要求。规则冲突、范围不明或需要例外时，保持现场并提交架构变更申请。

每项工作必须有 Issue 或维护者认可的等价任务记录，写明允许和禁止修改的路径。允许路径还须符合模块边界和维护权限。新增改动范围必须先更新任务并取得维护者批准。Agent 的文件、工具、远端及生产权限以实际授权为限。

## 技术栈与边界

目标架构以平台仓库 `docs/reference/NEXUS_GRID_TECHNICAL_DESIGN_V1.1.md` 中可追溯的 V1.1 条款为准。缺失章节内容待来源确认。

当前基线为 Go 1.24 Agent 使用 WebSocket 与平台通信，通过 HTTP 调用 TEI。当前使用 Compose 管理容器，用 `nvidia-smi` 探测 GPU。Go 模块在 `agent-go/`，入口是 `agent-go/cmd/agent/`。V1.1 目标为 Go Agent、Docker Go SDK 与 NVIDIA NVML。不提供 Desktop 客户端与本地 IPC（2026-11-29 维护者决定移除，否决记录见 [ADR 0003](docs/adr/0003-desktop-lifecycle.md)）。冻结现有依赖和平台，新增框架、构建工具、基础设施及公共契约变更须先取得 ADR 批准。保持模块化单体及独立 Miner。两仓分别管理 Git、构建、测试和交付，禁止跨仓相对路径依赖和直接共享数据库。禁止未经批准引入 React、Next.js、shadcn/ui、重复 UI 框架、gRPC、Kafka、NATS 或微服务通信框架。

代码风格、命名、模块依赖、接口和数据变更规则见 [CONVENTIONS.md](docs/CONVENTIONS.md)。敏感值只能在获准的位置配置。现行开发命令和安全边界见 [开发与运行手册](docs/runbooks/DEVELOPMENT.md)。

## 领域规范

- [产品范围](docs/PRODUCT.md)、[模块架构](docs/ARCHITECTURE.md)和 [Miner 专项规范](docs/miner/README.md)定义 Agent、GPU 与 Runtime 边界。
- [契约](docs/API_STANDARDS.md)、[安全](docs/SECURITY.md)、[测试](docs/TESTING.md)和[部署](docs/DEPLOYMENT.md)定义交付标准。
- [路线图](docs/ROADMAP.md)与 [ADR](docs/adr/README.md)记录目标、偏差与独立立项条件。Miner 数据归本地运行所有者管理，禁止访问平台数据库。
- [MVP V1.0 Miner 验收标准](docs/mvp/MINER_ACCEPTANCE_CRITERIA.md)定义真实 GPU、首发 OS 与发布证据。

## 检查与交付

在 `agent-go/` 运行 `go vet ./...` 和 `go test -race ./...`。TEI 使用测试替身。 相关联的集成测试与运行前置条件见 [开发与运行手册](docs/runbooks/DEVELOPMENT.md)。

### 门禁入口

仓库门禁脚本在 `.github/scripts/`，`Taskfile.yml` 汇总本地入口；CI 运行同一组脚本（WSL/Linux）。

```bash
task verify          # build、gofmt、vet、race 测试、架构与协议门禁、负向自检
task verify:compose  # 两种 COMPOSE_PROFILES、bootstrap、网络与端口边界（需要 Docker）
task verify:scope ALLOWED_PATHS="AGENTS.md .github/ Taskfile.yml"
sh .github/scripts/self-test.sh   # 证明每个门禁会拒绝违规输入
```

- `check-scope.sh`：PR 正文必须有一行 `Allowed-Paths: <空格分隔路径>`（目录以 `/` 结尾）；变更文件必须全部落在此列表内。`.env`、私钥等路径始终拒绝。
- `check-architecture.sh`：禁止跨仓导入、平台数据库驱动、gRPC/Kafka/NATS/HTTP 框架和相对 `replace`；`protocol`、`gpu`、`signing` 不得依赖传输或运行时层。
- `check-protocol.sh`：校验 `agent-go/internal/protocol/testdata/wire/` 的固定 SHA-256 并运行协议测试。跨仓字节一致性由平台仓库的 wire job 验证；更新清单必须与 fixture 变更一起审查。
- `check-compose.sh`：每个模型 profile 仅启动 agent 与该模型推理容器，bootstrap 不启动 agent，推理网络内部且无发布端口，agent 同时接入 inference 与 egress。

门禁脚本与其自检是交付规则的一部分。修改门禁必须在本任务允许路径内，并在 PR 中附正常输入与违规输入的输出。

一个任务一个主要 Agent，使用独立分支及隔离工作目录。保留已有工作区改动。禁止直接向 `main` 提交或推送，禁止绕过 CI、删除测试或自行扩大范围。通过 PR 交付，正文须含 `Allowed-Paths:`（见 `.github/pull_request_template.md`），记录验证命令及输出，未执行项标注 `Not run` 并说明原因。高风险 PR 必须由独立 Reviewer 审查。合并时确认 PR head 对应的 CI 为绿色，并使用 `gh pr merge --match-head-commit <reviewed-sha>`。详见 [AI_DEVELOPMENT.md](docs/AI_DEVELOPMENT.md)。

本地防线：运行一次 `git config core.hooksPath .githooks`，之后 `pre-push` 会拒绝直推 `main`。该 hook 只在本地生效，`--no-verify` 可绕过；服务端由 main 上的 ruleset 兜底（禁止直推、禁止强推、要求 PR 与 CI）。
