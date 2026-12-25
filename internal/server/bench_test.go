package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/cache"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/limiter"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/provider"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/store"
)

func newBenchServer(upstreamDelay time.Duration, cacheEntries int) (*Server, []byte, []byte) {
	router := provider.NewRouter([]provider.Provider{
		provider.NewMockProvider("mock-primary", upstreamDelay),
		provider.NewMockProvider("mock-fallback", upstreamDelay),
	})
	semCache := cache.New(true, 10*time.Minute, 0.72, cacheEntries+50)
	lim := limiter.New(1_000_000, 10_000.0)
	st := store.New("")
	srv := New(router, semCache, lim, st, nil)

	exactPayload, _ := json.Marshal(models.ChatCompletionRequest{
		Model:    "gpt-4o-mini",
		Messages: []models.ChatMessage{{Role: "user", Content: "Explain Raft consensus algorithm"}},
	})
	paraphrasedPayload, _ := json.Marshal(models.ChatCompletionRequest{
		Model:    "gpt-4o-mini",
		Messages: []models.ChatMessage{{Role: "user", Content: "Please explain the Raft consensus algorithm?"}},
	})

	respTemplate := models.ChatCompletionResponse{
		ID:     "bench",
		Object: "chat.completion",
		Model:  "gpt-4o-mini",
		Choices: []models.Choice{{
			Index:        0,
			Message:      models.ChatMessage{Role: "assistant", Content: "Raft elects one leader per term and replicates logs to a majority quorum."},
			FinishReason: "stop",
		}},
		Usage: models.Usage{PromptTokens: 12, CompletionTokens: 16, TotalTokens: 28},
	}
	scope := cache.CacheScope{Tenant: "bench-tenant", Model: "gpt-4o-mini"}
	semCache.Store(scope, []models.ChatMessage{{Role: "user", Content: "Explain Raft consensus algorithm"}}, respTemplate, 0.0001)
	// Populate truly distinct entries directly so semCache holds exactly cacheEntries items.
	for i := 0; i < cacheEntries-1; i++ {
		msg := []models.ChatMessage{{Role: "user", Content: fmt.Sprintf("module%d alpha%d beta%d gamma%d delta%d", i, i*3, i*7, i*11, i*13)}}
		semCache.Store(scope, msg, respTemplate, 0.0001)
	}
	if got := semCache.Len(); got != cacheEntries {
		panic(fmt.Sprintf("expected %d cache entries, got %d", cacheEntries, got))
	}
	return srv, exactPayload, paraphrasedPayload
}

func BenchmarkProxyExactCacheHit(b *testing.B) {
	srv, exactPayload, _ := newBenchServer(0, 500)
	h := srv.Handler()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(exactPayload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Tenant-Key", "bench-tenant")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", rr.Code)
		}
	}
}

func BenchmarkProxySemanticCacheHit(b *testing.B) {
	srv, _, paraphrasedPayload := newBenchServer(0, 500)
	h := srv.Handler()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(paraphrasedPayload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Tenant-Key", "bench-tenant")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || rr.Header().Get("X-Gateway-Cache") != "HIT_SEMANTIC" {
			b.Fatalf("expected HIT_SEMANTIC, got %d %q", rr.Code, rr.Header().Get("X-Gateway-Cache"))
		}
	}
}

func BenchmarkProxyConcurrentExactHits(b *testing.B) {
	srv, exactPayload, _ := newBenchServer(0, 500)
	h := srv.Handler()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(exactPayload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Tenant-Key", "bench-tenant")
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				b.Fatalf("unexpected status %d", rr.Code)
			}
		}
	})
}

func TestLatencyPercentilesSummary(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping latency percentile summary in -short mode")
	}
	const n = 2000
	srv, exactPayload, paraphrasedPayload := newBenchServer(0, 500)
	h := srv.Handler()

	measure := func(name string, payload []byte, workers int) {
		latencies := make([]time.Duration, n)
		startAll := time.Now()
		var wg sync.WaitGroup
		perWorker := n / workers
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				offset := id * perWorker
				for i := 0; i < perWorker; i++ {
					t0 := time.Now()
					req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("X-Tenant-Key", "bench-tenant")
					rr := httptest.NewRecorder()
					h.ServeHTTP(rr, req)
					latencies[offset+i] = time.Since(t0)
					if rr.Code != http.StatusOK {
						t.Errorf("unexpected status %d", rr.Code)
					}
				}
			}(w)
		}
		wg.Wait()
		elapsed := time.Since(startAll)
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		rps := float64(n) / elapsed.Seconds()
		t.Logf("%s (workers=%d, n=%d, 500 cache entries): p50=%v p95=%v p99=%v throughput=%.0f req/s",
			name, workers, n, latencies[n*50/100], latencies[n*95/100], latencies[n*99/100], rps)
	}

	measure("exact_hit_seq", exactPayload, 1)
	measure("exact_hit_c16", exactPayload, 16)
	measure("semantic_hit_seq", paraphrasedPayload, 1)
	measure("semantic_hit_c16", paraphrasedPayload, 16)
}
