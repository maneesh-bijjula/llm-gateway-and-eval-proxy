# Architecture Decision Records (ADRs)

## ADR-001: Zero-Dependency Go Standard Library Proxy
- **Decision:** Build the entire gateway (`net/http`, `sync/atomic`, `crypto/subtle`, `crypto/sha256`, `encoding/json`) with zero third-party Go modules in `go.mod`.
- **Why:** Eliminates supply-chain dependency bloat, keeps the container image minimal, simplifies `govulncheck` auditing, and yields predictable sub-millisecond proxy overhead (`~110k req/s` in-process exact hit, real TCP load tested in `cmd/loadtest`).

## ADR-002: RLock Fast Path & Partitioned Inverted Token Index for Semantic Caching
- **Decision:** Serve exact SHA-256 hits under `RLock` with atomic LRU timestamps before running tokenization, and partition semantic vector candidates by `(tenant, model, temperature, max_tokens)` using rarest-first inverted token indexes.
- **Why:** Full-cache linear cosine scans degrade linearly with cache size (`224 µs` at 500 entries). Partitioned inverted indexes cut semantic lookup to `3.8 µs` (**58.3×** speedup) while guaranteeing strict cross-tenant and parameter isolation.

## ADR-003: Atomic Pre-Flight USD Budget Reservation & Reconciliation
- **Decision:** Reserve estimated prompt + completion cost (`CheckAndReserve`) under mutex before dispatching upstream, then atomically release the reservation and commit actual spend (`SettleSpend`) on completion, cache hit, or failure.
- **Why:** Checking spend only *after* upstream responses allows concurrent bursts to blow past daily tenant budgets by `N × request_cost`. Verified with a 50-goroutine contention test (`TestConcurrentBudgetNeverOverspends`).

## ADR-004: Deferred SSE HTTP 200 Headers Until First Token
- **Decision:** Delay writing `Content-Type: text/event-stream` and status `200` on streaming requests until the upstream emits its first chunk.
- **Why:** Writing `200 OK` upfront forces pre-token upstream outages to masquerade as successful empty streams. Deferring headers lets OpenAI SDK clients observe true HTTP `502` responses and trigger retries cleanly.

## ADR-005: Bearer-First Tenant Identity & Constant-Time Admin Auth
- **Decision:** Derive the rate-limit and cache tenant key from the SHA-256 prefix of `Authorization: Bearer` before checking `X-Tenant-Key`, and guard `/api/*` and `/metrics` with constant-time `subtle.ConstantTimeCompare` when `GATEWAY_ADMIN_KEY` is configured.
- **Why:** Prevents authenticated callers from spoofing another tenant's quota bucket or reading cached completions via an untrusted header.

## ADR-006: Atomic Temp-File + fsync + Rename Disk Persistence
- **Decision:** Persist `evals.json` and `runs.json` via `os.CreateTemp`, `Chmod(0600)`, `Sync()`, `Close()`, and `os.Rename()`, falling back safely to seeded defaults on malformed files.
- **Why:** Direct `os.WriteFile` truncation leaves partially written JSON on process crash or `SIGKILL`, corrupting golden eval suites across restarts.
