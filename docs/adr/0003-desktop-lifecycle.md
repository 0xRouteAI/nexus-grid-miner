# Desktop、IPC 与 Agent 生命周期

状态 **已否决（2026-11-29，维护者决定）**

## 现状

当前 Agent 为独立 Go 进程，平台 Miner Dashboard 是 Web 应用。仓内无 Desktop 或 IPC 实现。

## 决定

移除 Desktop 客户端（Wails/Vue）与受限本地 IPC 的全部目标范围。权威记录见平台仓库 `docs/adr/0008-remove-miner-desktop.md`。Miner 交付物为独立 Go Agent 与 Docker Compose，版本化发布与升级回退由 N5-03 承担。未来恢复 Desktop/IPC 须作为新 ADR 重新立项，不引用本记录的兼容承诺。

## 兼容与验收

无可实施验收项。保留本文以记录否决路径与依据。
