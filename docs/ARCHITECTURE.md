# Miner 架构

Miner 是独立 Go 模块。Agent 向平台发起 WS 连接，向受支持的本地 Runtime 发 HTTP 请求。产品边界见 [PRODUCT.md](PRODUCT.md)，现行协议见 [INTERFACES.md](INTERFACES.md)。

目标要求见平台仓库 `docs/reference/NEXUS_GRID_TECHNICAL_DESIGN_V1.1.md` 的 V1.1 已提供条款。下文的现状以本仓代码和配置为依据。

| 状态 | 领域 | 实现依据和目标 |
|---|---|---|
| IMPLEMENTED | Agent 与 Runtime | `cmd/agent` 组装、探测和重连；`engine` 处理 TEI HTTP 请求、健康和模型标识。 |
| PARTIAL | 部署、制品与契约 | Compose 和 PowerShell 可运行；已有 fixture 和文档，缺少版本化 Schema 分发及强制制品校验。 |
| MISMATCH | GPU 与生命周期 | `nvidia-smi` 与 Compose 是当前路径，目标使用 NVML 与 Docker Go SDK。 |
| PLANNED | Desktop、Benchmark、安装器与升级 | Wails/Vue UI、受限 IPC、规范化 Benchmark 与受管安装升级尚待实现。既有部署入口仍为 Compose 和 PowerShell。 |
| UNDECIDED | 管理面与兼容矩阵 | IPC 传输细节、安装器形式、支持驱动/系统矩阵及 UI token 分发待定。 |

## 边界和目录

| 现行位置 | 职责或目标映射 |
|---|---|
| `agent-go/cmd/agent` | 组装配置、身份、GPU、Runtime 和连接，未来对应 cmd/miner。 |
| `internal/config`、`gpu` | 本地配置和 GPU 发现；GPU 不依赖 Runtime 或传输。 |
| `internal/engine`、`catalogclient` | Runtime 能力、健康、模型目录与推理。当前 engine 使用 config、catalogclient 和 protocol。 |
| `internal/protocol`、`signing`、`wsclient` | 消息纯类型、签名及网络会话。wsclient 调用 Runtime，Runtime 不直接使用会话。包内 testdata 提供 fixture。 |
| Compose 与 PowerShell | 现行运行入口。未来 installer 和 `desktop/` 独立立项。 |

入口向下组装，GPU、签名和协议不依赖传输或 UI。新增 Runtime 接口应覆盖健康、身份、执行及有界停止。Desktop 只能访问批准的 IPC 服务。平台管理策略与本地操作权限各有所有者，禁止共享数据库和跨仓相对路径依赖。见 [Miner 专项规范](miner/README.md) 和 [ADR](adr/README.md)。
