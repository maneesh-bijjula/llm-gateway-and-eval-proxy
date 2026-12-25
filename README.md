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
    Client["App / OpenAI SDK"] --> Proxy["Go Gateway\n/v1/chat/completions"]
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
- **Security & observability:** optional constant-time `GATEWAY_ADMIN_KEY` guard for `/api/*` and `/metrics`, strict CORS origin allowlisting (`GATEWAY_ALLOWED_ORIGINS`), and Prometheus metrics (`gateway_requests_total`, `gateway_cache_hits_total`, `gateway_failovers_total`, `gateway_rate_limited_total`, `gateway_cost_usd_total`, `gateway_saved_usd_total`, `gateway_avg_ttft_ms`).
- **Zero external Go dependencies** (standard library only), multi-stage Alpine Docker build, and race-tested CI pipeline.

## Try It Live

The gateway runs publicly in deterministic demo mode (no API keys required):

- **Dashboard:** [https://llm-gateway-and-eval-proxy.onrender.com](https://llm-gateway-and-eval-proxy.onrender.com)
- **OpenAI Base URL:** `https://llm-gateway-and-eval-proxy.onrender.com/v1`
- **Prometheus Metrics:** [https://llm-gateway-and-eval-proxy.onrender.com/metrics](https://llm-gateway-and-eval-proxy.onrender.com/metrics)

### Drop-in OpenAI SDK Example

```python
from openai import OpenAI

client = OpenAI(
    base_url="https://llm-gateway-and-eval-proxy.onrender.com/v1",
    api_key="demo-tenant-key",
)

resp = client.chat.completions.create(
    model="gpt-4o-mini",
    messages=[{"role": "user", "content": "Explain Raft consensus algorithm"}],
)
print(resp.choices[0].message.content)
```

### curl Examples

```bash
# 1. Seed cache (x-gateway-cache: MISS)
curl -si https://llm-gateway-and-eval-proxy.onrender.com/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Explain Raft consensus algorithm"}]}' | grep -i x-gateway-

# 2. Paraphrased query hits semantic cache (x-gateway-cache: HIT_SEMANTIC)
curl -si https://llm-gateway-and-eval-proxy.onrender.com/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Please explain the Raft consensus algorithm?"}]}' | grep -i x-gateway-

# 3. Simulated primary failure fails over cleanly (x-gateway-provider: mock-fallback)
curl -si https://llm-gateway-and-eval-proxy.onrender.com/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","x_simulate_fault":"primary_500","messages":[{"role":"user","content":"Explain Raft consensus algorithm"}]}' | grep -i x-gateway-
```

## Run Locally

```bash
git clone https://github.com/maneesh-bijjula/llm-gateway-and-eval-proxy.git
cd llm-gateway-and-eval-proxy
docker compose up --build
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

## Benchmarks

Measured locally on **Apple M3** (`darwin/arm64`, Go 1.27.5) with **500 distinct warm cache entries** (`go test -race` passing). HTTP proxy benchmarks exercise the full in-process handler stack (`httptest`: JSON decode, atomic RPM/USD budget guard, tenant-isolated cache, trace recording, and response write; excludes network/TLS and upstream LLM API time).

### Before vs. After Cache Optimization

| Benchmark (500 cache entries) | Baseline | Optimized | Speedup |
| --- | ---: | ---: | ---: |
| `ExactLookup` (cache package) | `5,363 ns/op` · `4,335 B` · `52 allocs` | **`363 ns/op`** · `464 B` · `13 allocs` | **14.8× faster** (9.3× less alloc) |
| `SemanticLookup` (shared `"Explain"` prefix) | `224,331 ns/op` · `4,539 B` · `53 allocs` | **`3,846 ns/op`** · `3,458 B` · `48 allocs` | **58.3× faster** |
| `SemanticLookupMiss` | `323,535 ns/op` · `4,742 B` · `74 allocs` | **`4,366 ns/op`** · `3,594 B` · `70 allocs` | **74.1× faster** |
| `ProxyExactCacheHit` (full HTTP stack) | `14,744 ns/op` · `100 allocs` | **`9,001 ns/op`** · `60 allocs` | **1.6× faster** (40% fewer allocs) |
| `ProxySemanticCacheHit` (full HTTP stack) | `243,379 ns/op` | **`13,747 ns/op`** | **17.7× faster** |

### Concurrent Latency & Throughput (`n = 2,000`, 500 cache entries)

| Workload | Workers | `p50` | `p95` | `p99` | Throughput |
| --- | ---: | ---: | ---: | ---: | ---: |
| Exact cache hit (before → after) | 1 | `10.8 µs` → **`6.1 µs`** | `50.1 µs` → `35.5 µs` | `86.0 µs` → `70.8 µs` | `59,014` → **`88,078 req/s`** |
| Exact cache hit (before → after) | 16 | `33.9 µs` → **`12.3 µs`** | `767.8 µs` → `749.0 µs` | `1.19 ms` → `1.30 ms` | `77,840` → **`110,458 req/s`** |
| Semantic cache hit (before → after) | 1 | `245.2 µs` → **`8.3 µs`** | `269.2 µs` → `38.2 µs` | `462.3 µs` → `64.0 µs` | `4,012` → **`73,273 req/s`** |
| Semantic cache hit (before → after) | 16 | `3.89 ms` → **`23.0 µs`** | `4.20 ms` → `777.4 µs` | `4.30 ms` → `1.23 ms` | `4,039` → **`84,466 req/s`** |

**What changed:**
- Short-circuited exact SHA-256 hits under `RLock` before tokenization/embedding, with atomic LRU timestamp updates (`sync/atomic.Int64`) so concurrent reads never block on a write lock.
- Replaced the global `O(N)` entry scan with tenant/model/option-partitioned inverted token indexes, ordering query posting lists rarest-first to skip boilerplate high-DF terms (e.g. `"explain"`).
- Replaced regex/lowercase string allocations with a single-pass ASCII tokenizer and lazy TTL checks on read.

Reproduce anytime:

```bash
go test -run '^$' -bench=. -benchmem ./internal/cache ./internal/server
go test -v -run TestLatencyPercentilesSummary ./internal/server
```

## Verification

```bash
go vet ./... && go test -race ./...
cd web && npm ci && npm run typecheck && npm run build
```

## License

MIT — see [LICENSE](LICENSE).
