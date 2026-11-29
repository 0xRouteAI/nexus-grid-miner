# Miner 部署

Compose 按 GPU 选 TEI 镜像，先 bootstrap 下载模型，再进入常态离线模式。每个 Agent 配唯一节点标识，保持一 GPU 一模型的现有 Compose 基线。

Windows 脚本构建和运行 Go Agent。TEI 由操作员预先启动。绑定生产网关、更新镜像/模型或本机权限前须审查发布来源与回退路径。Agent 向网关发起连接，Runtime 不对外暴露。见 [开发与运行手册](runbooks/DEVELOPMENT.md) 和 [Windows 手册](../RUN_WINDOWS.md)。
