Allowed-Paths: <space-separated repo-relative paths from the Issue allowlist; a trailing / means a directory>

## 任务与范围

- Task ID 与 Issue
- 允许与禁止修改的路径
- 变更文件及目的
- 关联 ADR、跨仓 PR 与兼容性

## 验证

填写每条实际命令和结果。未执行项写 `Not run` 并附原因。

## 审查与合并

- [ ] 差异在获准范围内，已保留既有测试和工作区改动。
- [ ] 正文 `Allowed-Paths:` 已按 Issue 填写，且所有变更落在其中（CI scope gate）。
- [ ] `task verify`（或等价命令）与 gate 自检已执行，输出已附。
- [ ] 高风险变更已有独立 Reviewer 和相关维护者审批，或在正文记录不适用。
- [ ] PR head 的必需检查通过。合并时按同一 head SHA 执行。
