# ComfyUI 生图后端（自构建）

`image` profile 用 ComfyUI 提供生图能力。这里只保存构建上下文：ComfyUI 本身从上游仓库的**固定 commit** 构建，模型权重不 baked 进镜像。

## 为什么自构建

社区镜像（例如 `ghcr.io/ai-dock/comfyui`，已核实存在 `latest-cuda`、`cuda-12.1.0-runtime-22.04` 等 tag）通过各自的 supervisor 启动、默认带鉴权，且 ComfyUI 版本由镜像内部的更新机制决定，无法在本仓锁定"某个 ComfyUI commit + 某个 API 行为"这一配对。为了让 agent 依赖的 `/prompt`、`/history`、`/view`、`/object_info`、`/system_stats`、`/interrupt` 契约可复现，这里直接构建。

## 固定版本

- ComfyUI commit：`89f6f3d5e3c60deb13d82573bd1aeb85908f12e7`
- 基础镜像：`python:3.12-slim`
- PyTorch wheel：`https://download.pytorch.org/whl/cu126`

换版本时改 `Dockerfile` 的 `COMFYUI_REF`（compose 里也可用 `COMFYUI_REF` 覆盖），并在 PR 里附 `/prompt` 工作流与 `/history` 响应形状的核对结果。

## 启动参数

```
python main.py --listen 0.0.0.0 --port 7860
```

`--listen 0.0.0.0` 是必须的：agent 通过 compose 的内部网络访问，不发布端口到宿主机。

## 放置 checkpoint

镜像不包含权重。启动后把 checkpoint 复制进 `checkpoints` 卷，再重启：

```bash
docker compose --profile image up -d image
docker compose cp ./sd_xl_base_1.0.safetensors image:/app/models/checkpoints/
docker compose restart image
```

ComfyUI 的 `/object_info/CheckpointLoaderSimple` 会把 `models/checkpoints` 下的文件名列为可选 `ckpt_name`；agent 在注册前用这个列表校验目录里的 `model_ref`，列表里没有就拒绝接单。

## 换模型（例如 Flux 类）

1. 把新权重放进 `checkpoints/`（Flux 需要的 text encoder/VAE 放到对应 `models/*` 目录并挂载）；
2. 在平台模型目录里把该版本的 `model_ref` 改成新 checkpoint 文件名；
3. agent 不改代码：工作流模板固定，`ckpt_name` 来自目录条目。

注意：当前工作流模板是 SDXL 形状的 txt2img 图（`CheckpointLoaderSimple → CLIPTextEncode ×2 → EmptyLatentImage → KSampler → VAEDecode → SaveImage`）。SDXL 系列以及"单文件整合包"形式的 Flux 类 checkpoint 都可以直接用这张图加载，属于"只换 checkpoint + 目录条目"；如果某模型必须以分离的 UNet + 双 CLIP + VAE 形式加载，则需要给 agent 增加工作流模板，这是另一类改动。
