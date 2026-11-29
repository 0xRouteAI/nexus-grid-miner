# Miner 测试规范

在 `agent-go/` 执行 `go build ./...`、`go vet ./...`、`go test ./...` 和 `go test -race ./...`。提交前用 `gofmt -l` 检查改动的 Go 文件。单元测试使用 `internal/teitest`，覆盖注册签名、协议序列化、目录选择、Runtime 健康、deadline 和断线清理。

在仓库根按 [开发手册](runbooks/DEVELOPMENT.md) 验证两种 Compose profile、bootstrap 与 Agent 镜像。真实 GPU 验证记录 GPU、驱动、镜像 Digest、模型、离线启动和错误行为。平台协同测试由平台工作流运行，验证约定的版本矩阵。

golangci-lint、版本化 Schema 校验以及受管 Runtime 和 Desktop 生命周期测试属于规划。PR 写实际命令、输出和 `Not run` 理由。
