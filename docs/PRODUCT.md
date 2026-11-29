# Miner 产品范围

- **IMPLEMENTED**。独立 Agent，注册受支持节点，从平台获取任务，经 TEI 执行 embedding 或 rerank，再回传结果。
- **IMPLEMENTED**。部署基线为单 GPU、单模型、单 Agent 进程的 Compose 路径，以及连接外置 TEI 的 Windows 原生脚本。
- **PARTIAL**。已有 GPU 探测、Runtime 健康与模型身份检查和 heartbeat。版本化契约、制品验证与硬件矩阵仍待补充。
- **PLANNED**。Benchmark、版本化发布与升级回退。Desktop 客户端与本地 IPC 已移除（2026-11-29），Agent 经 Compose 拉起。
- **UNDECIDED**。支持的发布渠道、操作系统与驱动矩阵。积分与奖励沿用平台现行行为，Miner 禁止直写平台账本。

现行参数见 [README](../README.md) 和 [接口说明](INTERFACES.md)。
