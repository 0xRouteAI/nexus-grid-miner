# Miner 架构决策记录

现行兼容约束由本文记录，实施变更分别申请。每条 ADR 记录状态、日期、审查者、影响、兼容和回滚。V1.1 技术条款由平台仓库 `docs/reference/NEXUS_GRID_TECHNICAL_DESIGN_V1.1.md` 维护。该文档标记了来源与待补章节，实施迁移仍需单独审批。

- [GPU 与 NVML 兼容](0001-gpu-detection.md)
- [Runtime 生命周期与制品完整性](0002-runtime-and-model-integrity.md)
- [Desktop、IPC 与 Agent 生命周期](0003-desktop-lifecycle.md)（已否决 2026-11-29）
- [平台契约与 Miner 验证](0004-platform-compatibility.md)
- [本地状态与 SQLite 驱动](0005-local-state-sqlite.md)
