# 本地状态与 SQLite 驱动

状态 **已采用（N2-02，2026-11-29）**

## 现状

Agent 的部署记录与任务回执只存在进程内存中。进程重启后无法知道上一版本部署到哪一步，未确认的回执也没有落点；N3-01 的签名回执重放需要先有本地 outbox。

## 约束与决定

- 本地状态使用单文件 SQLite，单进程、单写者（`database/sql` 只开一个连接）。路径由 `LOCAL_STATE_PATH` 覆盖，默认在运行用户的缓存目录 `nexus-grid/miner/localstate.db`；容器内 `/app` 属运行用户，无需额外卷即可跨容器重启保留。
- 驱动选 `modernc.org/sqlite` v1.34.5：纯 Go、无 cgo，镜像保持 `CGO_ENABLED=0`，构建不需要 gcc；版本与平台仓库演示 SQLite 相同。驱动只由 `internal/localstate/` 导入。
- Schema 由 `PRAGMA user_version` 管理，迁移只追加。当前 v2 在 v1 的 outbox 上增加 `error_code`。发现数据库版本高于本二进制时拒绝启动，不做降级改写。
- 只存本地运行证据：部署期望/状态（模型、版本、Digest 摘要）与回执 outbox（Attempt/Task ID、输入输出摘要、签名、状态、错误码）。**不存私钥、不存原始任务输入或模型输出、不承载任何账本或资金数据**，也不访问平台数据库。
- 失败语义是失败关闭：库无法打开、文件头不是 SQLite 或 `quick_check` 不通过时，启动直接失败，Agent 不接任务；运行期 `SQLITE_FULL` 将 Store 标记为 degraded 并暂停写入，已提交数据仍可读，不回退到内存后静默丢弃。重启后没有悬挂预留。
- 本单不改 `wsclient`、`protocol`、`signing`。outbox 的发送与 ACK 接入属于 N3-01，本单只提供持久化与幂等语义（同一 Attempt 重复入队返回重复错误，ACK 幂等）。

## 兼容与验收

成本低，无公共契约变化。MA05 场景在 `internal/localstate` 单测中真实执行：关闭后重开（重启）、v1 → v2 升级保留数据、拒绝更新 schema、损坏文件、磁盘页数上限触发 `SQLITE_FULL`、子进程 SIGKILL 后已提交回执仍在且完整性检查通过。未执行真实磁盘写满整机的场景，以 SQLite 页数上限模拟并在 PR 记录。

回滚：删除 `internal/localstate/` 与 `cmd/agent` 的启动接线、从 `go.mod` 移除驱动即可回到无状态行为；N3-01 尚未接入，不存在需要迁移的线上 outbox。
