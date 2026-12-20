# nexus-agent（矿工端仓）

Nexus Grid 矿工端：`agent-go`，通过 `/ws/miner`（protocol v3）连接前后端仓的 nexus-miner。所有聊天模型走 LocalAI（`LOCAL_API_BASE`，OpenAI 兼容接口）；embedding/rerank 已移除。

| 目录 | 说明 |
|---|---|
| `cmd/agent/` | 矿工进程入口 |
| `internal/` | engine、gpu、protocol、signing、wsclient、catalogclient、config 等 |

注：LocalAI 随矿工端一同打包发布，源码在 `LocalAI/` 目录（上游 mudler/LocalAI，含其 LICENSE），与 agent-go 一起部署到矿工机运行。
