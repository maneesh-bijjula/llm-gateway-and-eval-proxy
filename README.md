# LLM Gateway & Eval Proxy

[![Live Demo](https://img.shields.io/badge/Live%20Demo-Render-10b981?logo=render&logoColor=white)](https://llm-gateway-and-eval-proxy.onrender.com)
[![CI](https://github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/actions/workflows/ci.yml/badge.svg)](https://github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-emerald.svg)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.24%20(stdlib)-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)

A zero-dependency **Go** OpenAI-compatible reverse proxy and **React/TypeScript** observability console built for reliable LLM and agent systems. It provides tenant-isolated semantic caching, automatic multi-provider failover, atomic per-tenant RPM and USD budget guardrails, SSE token streaming, Prometheus metrics, and trace-to-eval regression replay.

**[Open Live Demo →](https://llm-gateway-and-eval-proxy.onrender.com)** *(hosted on Render free tier — first request after idle takes ~15–30s to wake).*

## Architecture

```mermaid
flowchart LR
    Client["App / OpenAI SDK"] --> Proxy["Go Gateway (:8088)\n/v1/chat/completions"]
    Proxy --> Guard["Budget Guard\nRPM + Atomic USD Reservation"]
    Guard --> Cache["Semantic Cache\nTenant-Scoped · Cosine Similarity"]
    Cache -- "Hit" --> Client
    Cache -- "Miss" --> Router["Failover Router\nPrimary → Fallback"]
    Router --> Upstreams["OpenAI-Compatible\nUpstreams / Demo Mock"]
    Proxy --> Store["Traces & Golden Evals"]
    Proxy --> Metrics["Prometheus\n/metrics"]
    Store --> UI["React Dashboard\nWaterfall · Replay · Budgets"]
```

## Key Engineering Highlights

- **Drop-in OpenAI-compatible proxy** (`POST /v1/chat/completions`, `GET /v1/models`) supporting both JSON and **Server-Sent Events (SSE)** streaming. SSE `200` headers are deferred until the first emitted token so pre-token upstream failures return proper HTTP `502` errors instead of empty completions.
- **Tenant-isolated hybrid semantic cache:** combines SHA-256 exact match with L2-normalized token, stem-prefix, and character-trigram cosine similarity, TTL expiry, and LRU eviction. Entries are partitioned by tenant, model, `temperature`, and `max_tokens` to prevent cross-tenant data leaks and option mismatches.
- **Automatic multi-provider failover:** routes across an ordered upstream chain and strips gateway-only control fields (`x_cache_bypass`, `x_simulate_fault`) before forwarding to external OpenAI-compatible providers. Fault-injected requests always bypass cache lookup and storage.
- **Atomic rate limits & daily USD budgets:** reserves estimated cost pre-flight and reconciles actual spend on completion, cache hit, or failure — preventing concurrent bursts from exceeding daily caps. Derives tenant identity from `Authorization: Bearer` first so callers cannot spoof `X-Tenant-Key`.
- **Trace-to-eval replay loop:** inspects per-request span waterfalls (`budget_guard` → `semantic_cache` → `upstream_*`), promotes any production trace into a golden eval case, and replays the suite against candidate models with substring, JSON validity, latency, and cost-delta checks.
- **Security & observability:** optional constant-time `GATEWAY_ADMIN_KEY` guard for `/api/*` and `/metrics`, strict CORS origin allowlisting (`GATEWAY_ALLOWED_ORIGINS`), localhost-bound Docker Compose defaults, and Prometheus metrics (`gateway_requests_total`, `gateway_cache_hits_total`, `gateway_failovers_total`, `gateway_rate_limited_total`, `gateway_cost_usd_total`, `gateway_saved_usd_total`, `gateway_avg_ttft_ms`).
- **Zero external Go dependencies** (standard library only), multi-stage Alpine Docker build, and race-tested CI pipeline.

## Quick Start

```bash
git clone https://github.com/maneesh-bijjula/llm-gateway-and-eval-proxy.git
cd llm-gateway-and-eval-proxy
docker compose up --build
```

Open [http://localhost:8088](http://localhost:8088) for the observability dashboard. Runs immediately in deterministic demo mode with no API keys required.

### Drop-in OpenAI SDK Example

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
# 1. Seed cache (X-Gateway-Cache: MISS)
curl -si http://localhost:8088/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Explain Raft consensus algorithm"}]}' | grep -i x-gateway-

# 2. Paraphrased query hits semantic cache (X-Gateway-Cache: HIT_SEMANTIC)
curl -si http://localhost:8088/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Please explain the Raft consensus algorithm?"}]}' | grep -i x-gateway-

# 3. Simulated primary failure fails over cleanly (X-Gateway-Provider: mock-fallback)
curl -si http://localhost:8088/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","x_simulate_fault":"primary_500","messages":[{"role":"user","content":"Explain Raft consensus algorithm"}]}' | grep -i x-gateway-
```

## Configuration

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
| `GATEWAY_ADMIN_KEY` | _(empty)_ | Optional admin key protecting `/api/*` and `/metrics` |
| `GATEWAY_ALLOWED_ORIGINS` | _(empty)_ | Comma-separated CORS origin allowlist (empty = same-origin only) |

## Verification

```bash
go vet ./... && go test -race ./...
cd web && npm ci && npm run typecheck && npm run build
```

## License

MIT — see [LICENSE](LICENSE).
