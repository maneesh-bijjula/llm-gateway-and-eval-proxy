# LLM Gateway & Eval Proxy

[![CI](https://github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/actions/workflows/ci.yml/badge.svg)](https://github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-emerald.svg)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.24%20(stdlib)-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)

A zero-dependency **Go** OpenAI-compatible reverse proxy and **React/TypeScript** observability console built for reliable LLM & agent deployments. It adds exact + semantic caching, automatic multi-provider failover, per-tenant RPM/USD budget guardrails, SSE token streaming, Prometheus metrics, and one-click trace-to-eval regression replay.

Works out of the box in deterministic demo mode (no API keys required), or proxies real OpenAI-compatible endpoints via environment variables.

## Architecture

```mermaid
flowchart LR
    Client["App / OpenAI SDK"] --> Proxy["Go Gateway (:8088)\n/v1/chat/completions"]
    Proxy --> Guard["Budget Guard\nRPM + Daily USD"]
    Guard --> Cache["Semantic Cache\nSHA-256 + Cosine Similarity"]
    Cache -- "Hit" --> Client
    Cache -- "Miss" --> Router["Failover Router\nPrimary → Fallback"]
    Router --> Upstreams["OpenAI-Compatible\nUpstreams / Mock"]
    Proxy --> Store["Traces & Golden Evals\n(data/evals.json)"]
    Proxy --> Metrics["Prometheus\n/metrics"]
    Store --> UI["React Dashboard\nWaterfall · Replay · Budgets"]
```

## Features

- **Drop-in OpenAI-compatible proxy** (`POST /v1/chat/completions`, `GET /v1/models`) supporting both JSON and **Server-Sent Events (SSE)** token streaming.
- **Hybrid semantic cache** combining SHA-256 exact match with L2-normalized hybrid token/trigram cosine similarity, TTL expiry, and LRU eviction.
- **Automatic multi-provider failover** with fault injection (`x_simulate_fault`: `primary_500` or `primary_429`) to test resilience and inspect error/fallback spans in the trace waterfall.
- **Per-tenant rate limits & spend guardrails** keyed by `X-Tenant-Key` or hashed `Authorization: Bearer` token, returning `429` with `Retry-After` when limits are exceeded.
- **Trace-to-eval replay loop:** inspect request span waterfalls (`budget_guard` → `semantic_cache` → `upstream_*`), promote any trace into a golden eval case, and replay your suite against candidate models with substring, JSON validity, latency, and cost-delta checks.
- **Prometheus exporter** at `GET /metrics` (`gateway_requests_total`, `gateway_cache_hits_total`, `gateway_failovers_total`, `gateway_rate_limited_total`, `gateway_cost_usd_total`, `gateway_saved_usd_total`, `gateway_avg_ttft_ms`).
- **Zero external Go dependencies** (standard library only), multi-stage Alpine Docker image, Compose setup, and race-tested CI pipeline.

## Quick Start

### Docker Compose (Recommended)

```bash
docker compose up --build
```

Open [http://localhost:8088](http://localhost:8088) for the observability dashboard, or point any OpenAI SDK at `http://localhost:8088/v1`.

### Drop-in Python OpenAI SDK Example

```python
from openai import OpenAI

client = OpenAI(
    base_url="http://localhost:8088/v1",
    api_key="demo-tenant-key",
)

resp = client.chat.completions.create(
    model="gpt-4o-mini",
    messages=[{"role": "user", "content": "Explain Raft consensus algorithm"}],
)
print(resp.choices[0].message.content)
```

### curl Smoke Test

```bash
# 1. Seed cache
curl -s http://localhost:8088/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Explain Raft consensus algorithm"}]}' | jq .

# 2. Trigger a semantic cache hit
curl -si http://localhost:8088/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Please explain the Raft consensus algorithm?"}]}' | grep -i x-gateway-cache

# 3. Inspect Prometheus metrics
curl -s http://localhost:8088/metrics
```

## Deploy

Because the gateway includes a live **Go HTTP/SSE backend** (not a static site), deploy it as a container rather than GitHub Pages:

### Option 1: One-Click Render (Free HTTPS URL)

[![Deploy to Render](https://render.com/images/deploy-to-render-button.svg)](https://render.com/deploy?repo=https://github.com/maneesh-bijjula/llm-gateway-and-eval-proxy)

Uses [`render.yaml`](render.yaml) to run the multi-stage Docker image with health checks on `/healthz`. Works immediately in deterministic demo mode without API keys, or configure `OPENAI_API_KEY` in the Render dashboard. Note: Render's free tier sleeps after inactivity and uses ephemeral local disk, so `data/evals.json` resets on cold restarts unless a persistent disk is attached.

### Option 2: Prebuilt GHCR Container Image

Every push to `main` publishes a container image to GitHub Container Registry via [`.github/workflows/deploy.yml`](.github/workflows/deploy.yml) (`latest` is only updated from `refs/heads/main`).

New user-scoped GHCR packages default to **private** — either switch the package visibility to **Public** in GitHub → Packages settings, or authenticate first with a token holding `read:packages`:

```bash
# If the package is still private:
echo "$GH_TOKEN" | docker login ghcr.io -u maneesh-bijjula --password-stdin

# Pull and run (bind to localhost by default):
docker run --rm -p 127.0.0.1:8088:8088 ghcr.io/maneesh-bijjula/llm-gateway-and-eval-proxy:latest
```

## Configuration

Copy `.env.example` to `.env` to proxy real upstream providers:

| Variable | Default | Description |
| --- | --- | --- |
| `GATEWAY_PORT` | `PORT` or `8088` | HTTP listen port (falls back to cloud-injected `PORT`) |
| `GATEWAY_DATA_DIR` | `./data` | Persistence directory for `evals.json` and `runs.json` |
| `OPENAI_API_KEY` | _(empty)_ | Primary OpenAI-compatible key (empty = built-in deterministic mock) |
| `OPENAI_BASE_URL` | `https://api.openai.com/v1` | Primary upstream base URL |
| `FALLBACK_BASE_URL` | _(empty)_ | Optional fallback OpenAI-compatible upstream URL |
| `FALLBACK_API_KEY` | _(empty)_ | API key for fallback upstream |
| `CACHE_SIMILARITY_THRESHOLD` | `0.72` | Cosine similarity threshold for semantic hits |
| `DEFAULT_RPM_LIMIT` | `60` | Default per-tenant requests per minute |
| `DEFAULT_DAILY_USD_BUDGET` | `2.50` | Default per-tenant daily spend cap in USD |
| `GATEWAY_ADMIN_KEY` | _(empty)_ | When set, protects `/api/*` and `/metrics` via `X-Admin-Key` or `Authorization: Bearer` |
| `GATEWAY_ALLOWED_ORIGINS` | _(empty)_ | Comma-separated CORS origin allowlist (empty = same-origin only) |

## Local Development & Verification

```bash
# Backend checks & race tests
go vet ./...
go test -race -v ./...
go build -o /tmp/gateway ./cmd/gateway

# Dashboard typecheck & build
cd web && npm install && npm run typecheck && npm run build
```

Run `/tmp/gateway` from the repository root so it serves the compiled `web/dist` bundle on `http://localhost:8088`.

## License

MIT — see [LICENSE](LICENSE).
