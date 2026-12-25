# LLM Gateway & Eval Proxy

A zero-dependency Go OpenAI-compatible reverse proxy and React/TypeScript observability console for LLM and agent deployments. It adds tenant-isolated semantic caching, automatic multi-provider failover, atomic per-tenant RPM and USD budget guardrails, SSE token streaming, Prometheus metrics, and trace-to-eval regression replay.

**[Open Live Demo →](https://llm-gateway-and-eval-proxy.onrender.com)**

## Architecture

```mermaid
flowchart TD
    Client["App / OpenAI SDK"] --> Proxy["Go Gateway"]
    Proxy --> Guard["Budget Guard · RPM + Atomic USD Reservation"]
    Guard --> Cache["Semantic Cache · Tenant-Scoped Cosine Index"]
    Cache -- Hit --> Client
    Cache -- Miss --> Router["Failover Router · Primary → Fallback"]
    Router --> Upstreams["OpenAI-Compatible Upstreams"]
    Proxy --> Store["Traces & Golden Evals"]
    Proxy --> Metrics["Prometheus /metrics"]
    Store --> UI["React Dashboard · Waterfall · Replay · Budgets"]
```

## Key Engineering Highlights

- **OpenAI-compatible proxy** (`POST /v1/chat/completions`, `GET /v1/models`) supporting JSON and Server-Sent Events streaming. SSE `200` headers are deferred until the first token so pre-token upstream failures return HTTP `502`.
- **Tenant-isolated semantic cache:** combines SHA-256 exact match with L2-normalized token, stem-prefix, and character-trigram cosine similarity, TTL expiry, and LRU eviction. Entries are partitioned by tenant, model, `temperature`, and `max_tokens`.
- **Automatic multi-provider failover:** routes across an ordered upstream chain and strips gateway-only control fields (`x_cache_bypass`, `x_simulate_fault`) before forwarding upstream. Fault-injected requests bypass cache lookup and storage.
- **Atomic rate limits & daily USD budgets:** reserves estimated cost pre-flight and reconciles actual spend on completion, cache hit, or failure. Derives tenant identity from `Authorization: Bearer` first so callers cannot spoof `X-Tenant-Key`.
- **Trace-to-eval replay loop:** inspects per-request span waterfalls (`budget_guard` → `semantic_cache` → `upstream_*`), promotes traces into golden eval cases, and replays suites against candidate models with substring, JSON validity, latency, and cost-delta checks.
- **Security & observability:** optional constant-time `GATEWAY_ADMIN_KEY` guard for `/api/*` and `/metrics`, strict CORS origin allowlisting via `GATEWAY_ALLOWED_ORIGINS`, and Prometheus counters and gauges (`gateway_requests_total`, `gateway_cache_hits_total`, `gateway_failovers_total`, `gateway_rate_limited_total`, `gateway_cost_usd_total`, `gateway_saved_usd_total`, `gateway_avg_ttft_ms`).

## Live Endpoints

- **Dashboard:** https://llm-gateway-and-eval-proxy.onrender.com
- **OpenAI Base URL:** `https://llm-gateway-and-eval-proxy.onrender.com/v1`
- **Prometheus Metrics:** https://llm-gateway-and-eval-proxy.onrender.com/metrics

### OpenAI SDK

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

### curl

```bash
# Seed cache (x-gateway-cache: MISS)
curl -si https://llm-gateway-and-eval-proxy.onrender.com/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Explain Raft consensus algorithm"}]}' | grep -i x-gateway-

# Paraphrased query (x-gateway-cache: HIT_SEMANTIC)
curl -si https://llm-gateway-and-eval-proxy.onrender.com/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Please explain the Raft consensus algorithm?"}]}' | grep -i x-gateway-

# Simulated primary failure (x-gateway-provider: mock-fallback)
curl -si https://llm-gateway-and-eval-proxy.onrender.com/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "X-Tenant-Key: demo-default" \
  -d '{"model":"gpt-4o-mini","x_simulate_fault":"primary_500","messages":[{"role":"user","content":"Explain Raft consensus algorithm"}]}' | grep -i x-gateway-
```

## Benchmarks

Apple M3 (`darwin/arm64`), Go 1.27.5, 500 distinct warm cache entries. HTTP proxy benchmarks run the full in-process `httptest` handler stack excluding network/TLS and upstream model latency.

| Benchmark | Baseline | Optimized | Speedup |
| --- | ---: | ---: | ---: |
| `ExactLookup` | `5,363 ns/op` · `4,335 B` · `52 allocs` | **`363 ns/op`** · `464 B` · `13 allocs` | **14.8×** |
| `SemanticLookup` | `224,331 ns/op` · `4,539 B` · `53 allocs` | **`3,846 ns/op`** · `3,458 B` · `48 allocs` | **58.3×** |
| `SemanticLookupMiss` | `323,535 ns/op` · `4,742 B` · `74 allocs` | **`4,366 ns/op`** · `3,594 B` · `70 allocs` | **74.1×** |
| `ProxyExactCacheHit` | `14,744 ns/op` · `100 allocs` | **`9,001 ns/op`** · `60 allocs` | **1.6×** |
| `ProxySemanticCacheHit` | `243,379 ns/op` | **`13,747 ns/op`** | **17.7×** |

| Workload (`n = 2,000`, 500 entries) | Workers | `p50` | `p95` | `p99` | Throughput |
| --- | ---: | ---: | ---: | ---: | ---: |
| Exact cache hit | 1 | `10.8 µs` → **`6.1 µs`** | `50.1 µs` → `35.5 µs` | `86.0 µs` → `70.8 µs` | `59,014` → **`88,078 req/s`** |
| Exact cache hit | 16 | `33.9 µs` → **`12.3 µs`** | `767.8 µs` → `749.0 µs` | `1.19 ms` → `1.30 ms` | `77,840` → **`110,458 req/s`** |
| Semantic cache hit | 1 | `245.2 µs` → **`8.3 µs`** | `269.2 µs` → `38.2 µs` | `462.3 µs` → `64.0 µs` | `4,012` → **`73,273 req/s`** |
| Semantic cache hit | 16 | `3.89 ms` → **`23.0 µs`** | `4.20 ms` → `777.4 µs` | `4.30 ms` → `1.23 ms` | `4,039` → **`84,466 req/s`** |

Key changes: `RLock` exact-hit fast path before tokenization, atomic LRU timestamps (`sync/atomic.Int64`), tenant/model/option-partitioned inverted token indexes ordered rarest-first, lazy TTL checks on read, and a single-pass ASCII tokenizer.

```bash
go test -run '^$' -bench=. -benchmem ./internal/cache ./internal/server
go test -v -run TestLatencyPercentilesSummary ./internal/server
```

## Run Locally

```bash
git clone https://github.com/maneesh-bijjula/llm-gateway-and-eval-proxy.git
cd llm-gateway-and-eval-proxy
docker compose up --build
```

```bash
go vet ./... && go test -race ./...
cd web && npm ci && npm run typecheck && npm run build
```

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `GATEWAY_PORT` | `PORT` or `8088` | HTTP listen port |
| `GATEWAY_DATA_DIR` | `./data` | Persistence directory for `evals.json` and `runs.json` |
| `OPENAI_API_KEY` | — | Primary OpenAI-compatible API key |
| `OPENAI_BASE_URL` | `https://api.openai.com/v1` | Primary upstream base URL |
| `FALLBACK_BASE_URL` | — | Optional fallback OpenAI-compatible upstream URL |
| `FALLBACK_API_KEY` | — | API key for fallback upstream |
| `CACHE_SIMILARITY_THRESHOLD` | `0.72` | Cosine similarity threshold for semantic hits |
| `DEFAULT_RPM_LIMIT` | `60` | Default per-tenant requests per minute |
| `DEFAULT_DAILY_USD_BUDGET` | `2.50` | Default per-tenant daily spend cap in USD |
| `GATEWAY_ADMIN_KEY` | — | Optional admin key protecting `/api/*` and `/metrics` |
| `GATEWAY_ALLOWED_ORIGINS` | — | Comma-separated CORS origin allowlist |

## License

MIT — see [LICENSE](LICENSE).
