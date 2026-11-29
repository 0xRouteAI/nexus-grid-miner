# 现行开发与运行手册

## Run

One GPU, one model, one agent process. `COMPOSE_PROFILES` must be exactly `bge-m3` or `bge-reranker-v2-m3`; that profile is also the model the agent registers. `TEI_IMAGE` must match the GPU generation or the inference container fails with compute-cap / CUDA errors. A second GPU is a second copy of this directory with its own `GPU_DEVICE`, `NODE_ID`, and profile — not another service in the same compose file. The named volume `nexus-model-cache` is shared across those copies.

The inference container has no published ports and sits on an internal network. `HF_HUB_OFFLINE` defaults to 1, so weights must be pulled once before the normal stack:

```bash
docker compose -f docker-compose.yml -f docker-compose.bootstrap.yml up -d
# wait until logs show Ready, then:
docker compose -f docker-compose.yml -f docker-compose.bootstrap.yml down
docker compose up -d --build
```

If the control plane is on the host, set `SERVER_URL=http://host.docker.internal:8000` (compose adds that host alias). The agent dials out to `/ws/miner`; it does not listen for tasks.

Windows native (`.\start.ps1` / `.\stop.ps1` in this directory) builds `agent-go/bin/nexus-miner-agent.exe` and does not start TEI. TEI must already be running. Required env: `SERVER_URL`, `WALLET`, `MINER_PRIVATE_KEY`. `MINER_PRIVATE_KEY` is only for EIP-191 registration signatures, not chain transactions.

## Test

```bash
cd agent-go
go vet ./...
go test -race ./...
```

Tests use `internal/teitest` instead of a real TEI.

Before changing the wire format, read section F of [Miner Interfaces](../INTERFACES.md). The control plane copies of the protocol live in the other repository (`docs/WS_PROTOCOL.md`, `docs/MINER_INTERFACES.md`), not here. Do not put private keys or `.env` contents in issues, logs, or commits.

## Workspace practices

Run Go commands from `agent-go/` and Docker Compose from the repository root. Use native WSL paths when operating under WSL. Keep the optional parent `LESSONS.md` in view when available.

- [Miner configuration and runtime](../../README.md)
- [Miner interfaces and protocol change procedure](../INTERFACES.md)
- [Windows runtime](../../RUN_WINDOWS.md)
