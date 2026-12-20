# NEXUS GRID Miner

[中文](README.md) | **English**

[![CI](https://github.com/0xRouteAI/nexus-grid-miner/actions/workflows/ci.yml/badge.svg)](https://github.com/0xRouteAI/nexus-grid-miner/actions/workflows/ci.yml)
![Go 1.24](https://img.shields.io/badge/Go-1.24-00ADD8?logo=go)
![License: MIT](https://img.shields.io/badge/license-MIT-green)

## What is NEXUS GRID

NEXUS GRID is an **open, decentralized AI inference network**.

- **For developers**: call open-source models through one OpenAI-compatible API, pay per use, and **pay nothing for failed requests**.
- **For GPU owners**: anyone can connect an NVIDIA GPU to the network as a **node**, serve real requests and earn points for every completed task. No approval, no contract; join and leave whenever you like.

**This repository is the node software**: a small Go program (the agent) plus the
[LocalAI](https://github.com/mudler/LocalAI) inference server shipped alongside it
(the `LocalAI/` directory).

**One GPU serves one model, always through LocalAI chat** (OpenAI-compatible
`POST /v1/chat/completions`, streaming SSE supported). Currently available:

| Model | Use | VRAM |
|---|---|---|
| [`qwen3-8b`](https://huggingface.co/Qwen/Qwen3-8B) | general chat, served via LocalAI | 8 GB+ |

Whatever the network catalog publishes is what nodes run; new versions are discovered and adopted automatically, with no reinstall. Speech (kokoro) and image (sdxl) are the only artifact exceptions, served by their own backends (see below).

---

## Architecture: how a request reaches your GPU

```mermaid
flowchart LR
    U["User / app<br/>POST /v1/chat/completions<br/>with an API key"]

    subgraph NET["NEXUS GRID network"]
        direction TB
        GW["1 · Gateway<br/>check the API key<br/>hold the maximum cost"]
        SC["2 · Scheduler<br/>pick the best node"]
        CK["4 · Validate<br/>charge only on success<br/>credit the node's points"]
        GW --> SC
    end

    subgraph POOL["Node pool: each node = one GPU + one model"]
        direction TB
        N1["Node A · RTX 4090<br/>qwen3-8b"]
        N2["Node B · RTX 3090<br/>qwen3-8b"]
        N3["Node C · RTX 5080<br/>qwen3-8b"]
    end

    U -- HTTPS --> GW
    SC -- "3 · task over WebSocket" --> N1
    SC -. "on failure, retry on the next node" .-> N2
    N1 -- "result" --> CK
    CK -- "5 · response" --> U
```

**1 · Gateway**: the network checks the user's API key and holds the maximum possible cost of the request from their balance.

**2 · Scheduler**: it picks a node from the pool:

1. **Filter**: only nodes that are online, not banned, serving **this exact model version**, with enough VRAM and spare capacity. A node running model A never receives requests for model B, and vice versa.
2. **Rank**: fewest tasks in flight first, then highest reputation, then most completed tasks.

**3 · Task**: the task travels over the WebSocket **the node opened itself**, so nodes need no public IP and no open port. The node hands it to its local LocalAI, computes it on the GPU and sends the result (streamed deltas plus final usage) back.

**4 · Validate**: the network checks the result's shape (vector count, dimensions, score ranges and so on). Only then is the actual usage charged, the rest of the hold is returned to the user, and the node that did the work earns points.

**5 · Response**: the result goes back to the user.

**When something fails**: if a node times out, errors or returns an invalid result, the network **retries on a node of a different wallet**, up to 3 attempts per request. If every attempt fails, the whole hold is returned and the user pays nothing. Failing nodes lose reputation, and low-reputation nodes get less work.

### Timeline of one request

```mermaid
sequenceDiagram
    autonumber
    participant U as User
    participant G as NEXUS GRID network
    participant A as Node A (qwen3-8b)
    participant B as Node B (qwen3-8b)

    U->>G: POST /v1/chat/completions (API key)
    G->>G: check key, hold balance
    G->>G: schedule: pick node A
    G->>A: task
    A--xG: timeout / error
    G->>G: node A loses reputation, pick node B
    G->>B: same task
    B->>B: local LocalAI runs it on the GPU
    B->>G: result
    G->>G: valid: charge actual usage, credit B's points
    G->>U: chat reply (streamed)
```

### Inside a node

```mermaid
flowchart TB
    subgraph host["Your machine · one GPU"]
        direction TB
        subgraph agentbox["agent container (the only one with internet access)"]
            WS["connect and register<br/>heartbeat · tasks · reconnect"]
            ENG["task execution<br/>hands work to local LocalAI"]
            SIG["wallet signature<br/>proves you own the wallet"]
        end
        subgraph inner["internal network (no internet route)"]
            LAI["LocalAI inference server<br/>loads only the model you chose"]
        end
        ENG -- HTTP --> LAI
    end
    WS <-- "wss://your-domain/ws/miner" --> G["NEXUS GRID network"]
```

- **Outbound only**: the agent dials out; your machine exposes no port.
- **Inference is offline**: LocalAI sits on a network with no route to the internet, so it cannot quietly forward requests to another AI service and pretend to compute. The network also spot-checks results, and cheating wallets are banned as a whole.
- **The wallet only signs**: the private key signs a registration message on each connect to prove the wallet is yours. It never sends a transaction and needs no funds. Use a new EVM wallet.

---

## Run a node

### Prerequisites

- An NVIDIA GPU: RTX 20 series or newer, 8 GB+ VRAM.
- NVIDIA drivers (CUDA 12.2 or newer) and the [NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html).
- Docker and Docker Compose v2.
- A **new, dedicated EVM wallet** (see [About the wallet](#about-the-wallet)).
- The network's domain, e.g. `nexus.example.com`.

### About the wallet

A node needs an **EVM wallet**: an Ethereum-style address starting with `0x`. Any EVM wallet works (MetaMask, Rabby, OKX Wallet, ...).

- **The private key is only used for signing**: on every connect the node signs a registration message to prove the wallet is yours. **It never sends a transaction, never touches any assets, and the wallet needs no funds**; no chain needs to be selected.
- **Create a new wallet for this**: add a new account in your wallet app and export its private key into `.env`. **Never use a wallet that holds assets**: the key is stored in plain text on this machine.
- **Points are tied to this address**: log in to the miner dashboard with the same wallet to see your nodes, tasks and points.
- **Protect `.env`**: never upload, screenshot or share it. On Linux run `chmod 600 .env` so only you can read it.

### 1. Download and configure

```bash
git clone https://github.com/0xRouteAI/nexus-grid-miner.git
cd nexus-grid-miner
cp .env.example .env
```

Edit `.env` and fill in five values (keep comments on their own lines, never after a value):

```dotenv
SERVER_URL=nexus.example.com
WALLET=0xYourWalletAddress
MINER_PRIVATE_KEY=your_private_key
COMPOSE_PROFILES=chat
MODEL_NAME=qwen3-8b
```

| Value | Meaning |
|---|---|
| `SERVER_URL` | the network's domain is enough |
| `WALLET` | the new EVM wallet address (starts with `0x`); points are credited here |
| `MINER_PRIVATE_KEY` | that wallet's private key, **used only for signing**, never for transactions; never commit or share it |
| `COMPOSE_PROFILES` | **the one backend this GPU serves**: `chat` (LocalAI), `tts` or `image` |
| `MODEL_NAME` | for chat: the catalog slug this node serves (e.g. `qwen3-8b`); leave empty for tts/image |
| `LOCAL_API_BASE` | for chat: `http://localai:8080` (the compose service name, see `.env.example`) |
| `LOCALAI_IMAGE` | optional; defaults to `localai/localai:latest-gpu-nvidia-cuda-12`, must match your GPU/driver |

Also give the node a name, e.g. `NODE_ID=home-4090`.

### 2. Download the model (once)

The inference container has no internet access while serving, so download the model first with the bootstrap configuration:

```bash
docker compose -f docker-compose.yml -f docker-compose.bootstrap.yml up -d
docker compose -f docker-compose.yml -f docker-compose.bootstrap.yml logs -f
docker compose -f docker-compose.yml -f docker-compose.bootstrap.yml down
```

The second command keeps printing logs; press Ctrl+C once it shows `Ready`, then run the third. The model stays in a Docker volume and is never downloaded again.

### 3. Start the node

```bash
docker compose up -d --build
docker compose logs -f agent
```

`miner registered with server` means the node is online and taking tasks.

### Several GPUs in one machine

Run one node per GPU: copy this folder and change three values in the copy's `.env`:

```dotenv
GPU_DEVICE=1
NODE_ID=home-gpu1
COMPOSE_PROFILES=chat
MODEL_NAME=llama-3.1-8b
```

- `GPU_DEVICE` is the GPU's index in `nvidia-smi`.
- Each GPU can serve a different model.
- The same wallet can be used everywhere; all points go to it.
- Model files are shared by every node on the machine and downloaded once.

### Without Docker

You can build a single binary (Go 1.24+) and run LocalAI yourself (or any OpenAI-compatible local server such as llama.cpp or vLLM):

```bash
go build -trimpath -o bin/nexus-miner-agent ./cmd/agent
SERVER_URL=nexus.example.com WALLET=0x... MINER_PRIVATE_KEY=... MODEL=qwen3-8b \
  LOCAL_API_BASE=http://127.0.0.1:8080 ./bin/nexus-miner-agent
```

The local server must implement `GET /v1/models` for health checks and `POST /v1/chat/completions` (SSE when `stream: true`; a plain JSON reply is also accepted).
For Windows see [`RUN_WINDOWS.md`](RUN_WINDOWS.md) (Chinese).

### Artifact models: kokoro (speech) and sdxl (images)

These models return a file (audio, image) instead of a JSON result: the task frame carries an `upload` target, the agent `PUT`s the generated bytes and replies with `artifact` metadata (`mime`/`bytes`/`sha256`).

The bootstrap step above only pre-downloads LocalAI chat weights; the Kokoro image ships its model, and the ComfyUI checkpoint is copied in manually as shown below.

**Speech: Kokoro-FastAPI**

```dotenv
COMPOSE_PROFILES=tts
# default ghcr.io/remsky/kokoro-fastapi-gpu:v0.10.0-cu126
# RTX 50-series: ...:v0.10.0-cu128 (GPU only; no CPU variant)
KOKORO_IMAGE=ghcr.io/remsky/kokoro-fastapi-gpu:v0.10.0-cu126
```

The agent calls `POST /v1/audio/speech` (`input`=text, `voice`=voice, fixed `response_format=wav`, `speed=1.0`) and probes `GET /health`. Kokoro-FastAPI has no `/info` equivalent, so the model identity check is off by default; set `TTS_REQUIRE_MODEL_INFO_MATCH=true` to assert that `GET /v1/models` lists this route's catalog `model_ref` (not the weight hash). The `model` field of `POST /v1/audio/speech` is that same `model_ref`, so one agent can serve several TTS models by catalog entry.

**Images: ComfyUI**

The `image` profile builds [`deploy/comfyui/Dockerfile`](deploy/comfyui/Dockerfile) from a **pinned commit** and starts with `--listen 0.0.0.0 --port 7860`. The image ships no weights:

```bash
docker compose --profile image up -d image
docker compose cp ./sd_xl_base_1.0.safetensors image:/app/models/checkpoints/
docker compose restart image
```

The agent submits a fixed txt2img workflow to `POST /prompt`, polls `/history/{prompt_id}`, fetches the PNG from `/view` and uploads it. It probes `/system_stats` and, before registering, checks that `/object_info/CheckpointLoaderSimple` lists the catalog `model_ref`. Details in [`deploy/comfyui/README.md`](deploy/comfyui/README.md).

**Upgrading a model**: put the new checkpoint in `checkpoints/` and point the catalog version's `model_ref` at the file name; the agent needs no code change. SDXL-family and all-in-one Flux-class checkpoints share this workflow graph; a model that must load a separate UNet/text encoder/VAE needs an agent workflow-template change.

---

## What the node handles by itself

- **Disconnects**: reconnects automatically, starting at 1 second and backing off to at most 30 seconds.
- **Model updates**: reads the network's model catalog periodically and re-registers for a new version without a restart.
- **Inference server down**: checked every 30 seconds. While LocalAI / Kokoro / ComfyUI is down the node takes no work; it comes back online when the backend recovers.
- **Rejected by the network**: for example a retired version. The node refreshes the catalog and retries instead of crash-looping.
- **Shut down any time**: `docker compose down` or power off. Unfinished tasks are moved to other nodes.

---

## Troubleshooting

| Log line | Cause / fix |
|---|---|
| `SERVER_URL is required` / `WALLET is required` / `MINER_PRIVATE_KEY is required` | that value is missing from `.env` |
| `Set COMPOSE_PROFILES in .env` / `MODEL is required` | no model chosen for this GPU |
| `MODEL must name exactly one model` | one GPU serves one model; put a single model in `COMPOSE_PROFILES` |
| chat nodes stay offline / `MODEL is required` | `MODEL_NAME` is missing, or `LOCAL_API_BASE` does not point at LocalAI |
| `compute cap` / `CUDA` errors in the inference container logs | `LOCALAI_IMAGE` does not match the GPU, or the driver is too old |
| `MINER_PRIVATE_KEY belongs to ..., not WALLET ...` | the key and the wallet address are different accounts |
| `connection refused` / timeout | wrong `SERVER_URL`, a firewall, or a proxy that does not forward WebSockets |
| `no servable model yet; retrying` | LocalAI is still loading; wait for `Ready` |
| `model identity check failed` | the backend loaded a different model than the network expects |
| signature errors | the clock is off by more than 5 minutes; enable automatic time sync |
| `Unknown GPU` | install the NVIDIA Container Toolkit, or set `GPU_MODEL` / `VRAM_MB` in `.env` |
| `wallet is banned` | failed audits or repeated failures; contact the network operator to appeal |

Every interface, setting and automatic behavior is described in [`docs/INTERFACES.md`](docs/INTERFACES.md) (Chinese; JSON examples are language-neutral).

---

## Development

```bash
go vet ./...
go test -race ./...
```

| Path | Responsibility |
|---|---|
| `cmd/agent` | entry point: connect and reconnect with backoff; the supervisor keeps the servable model and re-registers when the catalog or health changes |
| `internal/wsclient` | WebSocket session: register, heartbeat, concurrent tasks, cancel in-flight work on disconnect |
| `internal/engine` | hands tasks to the local backend (LocalAI for chat); probes health and verifies model identity at startup |
| `internal/catalogclient` | reads the network's model catalog and decides which version this GPU can serve |
| `internal/signing` | wallet signature (EIP-191) |
| `internal/gpu` | detects GPU model and VRAM |
| `internal/protocol` | message formats exchanged with the network |
| `internal/localaitest` | LocalAI stand-in for tests |
| `LocalAI/` | the LocalAI source shipped with this repo (the miner's inference server) |

Issues and pull requests are welcome. Before changing the wire format, read section F of [`docs/INTERFACES.md`](docs/INTERFACES.md).
**Never paste private keys or `.env` files into issues, logs or commits.**

## Security

Please report security issues privately to the maintainers instead of opening a public issue.

## License

[MIT](LICENSE)
