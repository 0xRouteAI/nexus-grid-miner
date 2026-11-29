# Desktop、IPC 与 Agent 生命周期

状态 **已采用现行兼容约束，目标实施待独立审批**

## 现状

当前 Agent 为独立 Go 进程，平台 Miner Dashboard 是 Web 应用。仓内无 Desktop 或 IPC。

## 约束与决定

Desktop 采用 Wails/Vue 3 和受限本地 IPC，Agent 独立运行。目标目录与现行路径采取文档映射，物理迁移、安装器、升级机制单独审批。

## 兼容与验收

成本高。验证操作系统权限、IPC 版本与来源、授权停止、UI 退出、后台继续执行、升级失败、回滚及共享 token 的亮暗主题。
