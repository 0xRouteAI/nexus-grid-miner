# Miner 接口与契约消费

平台负责 HTTP OpenAPI、WS JSON Schema、错误码、协议版本和模型配置 Schema 的权威定义。OpenAPI、WS JSON Schema 和模型配置 Schema 属于待发布目标。当前实现依据是 [接口说明](INTERFACES.md)、protocol Go 类型及测试样例。平台发布后使用固定版本的可读制品，测试以独立检出或显式输入运行。

- 平台目录是 REST/JSON。Runtime 是由本地主体配置的受支持 HTTP API。Agent 对请求体、结果、deadline 和错误做边界检查。
- 生产使用 WSS 和证书校验。Miner 依据现有版本协商、安全签名、钱包与节点 ID 注册，维持心跳和退避重连。
- 任务与结果按任务 ID、版本和连接关联。断线及 deadline 取消本地执行。v2 的远程取消仍为保留能力。对重投、去重窗口和晚到结果的变化须有批准 ADR。
- 平台的既有幂等性和结算语义必须保留。WS v2 的新消息、新必填字段、签名原文和错误语义需要兼容矩阵及审查。
- Desktop 与本地 IPC 已否决（2026-11-29），见 [ADR 0003](adr/0003-desktop-lifecycle.md)。
