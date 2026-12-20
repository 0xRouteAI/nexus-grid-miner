# syntax=docker/dockerfile:1
#
# ComfyUI, pinned to an upstream commit. NEXUS GRID's agent talks to the
# stable HTTP API only: POST /prompt, GET /history/{prompt_id}, GET /view,
# GET /object_info/CheckpointLoaderSimple, GET /system_stats, POST /interrupt.
#
# Build:
#   docker build -t nexus-grid-comfyui:local deploy/comfyui
#
# The model checkpoint is NOT baked in; mount it at
# /app/models/checkpoints (see deploy/comfyui/README.md).

FROM python:3.12-slim

# ComfyUI commit this image is built from. Bump deliberately; the agent's
# workflow template targets this API surface.
ARG COMFYUI_REF=89f6f3d5e3c60deb13d82573bd1aeb85908f12e7
# CUDA wheel index; override for a different driver/toolkit pairing.
ARG TORCH_INDEX=https://download.pytorch.org/whl/cu126

ENV DEBIAN_FRONTEND=noninteractive \
    PYTHONUNBUFFERED=1 \
    PIP_NO_CACHE_DIR=1

RUN apt-get update && apt-get install -y --no-install-recommends \
        git \
        libgl1 \
        libglib2.0-0 \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /app

RUN git clone https://github.com/comfyanonymous/ComfyUI.git . \
    && git checkout --detach "${COMFYUI_REF}" \
    && rm -rf .git

RUN pip install torch torchvision torchaudio --index-url "${TORCH_INDEX}" \
    && pip install -r requirements.txt

RUN mkdir -p models/checkpoints models/vae models/loras output

EXPOSE 7860

# --listen is required: the agent reaches ComfyUI over the compose network.
CMD ["python", "main.py", "--listen", "0.0.0.0", "--port", "7860"]
