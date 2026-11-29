# Miner 工程路线

| 项 | 状态 | 启动或退出条件 |
|---|---|---|
| Go Agent、TEI 和现行 Compose | IMPLEMENTED | 验证平台兼容与现有运行路径。 |
| 固定契约产物、镜像和模型完整性 | PARTIAL | 发布平台契约，覆盖现有 fixtures；批准制品来源、Digest 与模型校验。 |
| Docker Go SDK 与 NVML | MISMATCH | 分别立项，保留 Compose、GPU 探测和故障降级。 |
| Benchmark、版本化发布 | PLANNED | 以边界、设备生命周期和权限验收为起点。Desktop 与 IPC 已否决（2026-11-29）。 |
| 支持平台、升级通道与协议扩展 | UNDECIDED | 先建立批准的兼容矩阵和发布策略。 |

变更见 [ADR 索引](adr/README.md)。
