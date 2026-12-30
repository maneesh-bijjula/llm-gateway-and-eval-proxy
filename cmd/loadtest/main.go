package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/cache"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/limiter"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/provider"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/server"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/store"
)

func mockOpenAIResponse(content string) []byte {
	b, _ := json.Marshal(map[string]any{
		"id":      "chatcmpl-lt",
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   "gpt-4o-mini",
		"choices": []map[string]any{{
			"index":         0,
			"message":       map[string]string{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
		"usage": map[string]int{"prompt_tokens": 12, "completion_tokens": 16, "total_tokens": 28},
	})
	return b
}

func pct(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int((p / 100.0) * float64(len(sorted)-1))
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func runCase(name, url string, body []byte, tenant string, total, conc int, client *http.Client) (float64, float64, float64, float64, int64) {
	lats := make([]float64, total)
	var errs atomic.Int64
	var idx atomic.Int64

	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < conc; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(idx.Add(1) - 1)
				if i >= total {
					return
				}
				t0 := time.Now()
				req, _ := http.NewRequest(http.MethodPost, url+"/v1/chat/completions", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Tenant-Key", tenant)
				resp, err := client.Do(req)
				if err != nil {
					errs.Add(1)
					lats[i] = float64(time.Since(t0).Microseconds()) / 1000.0
					continue
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					errs.Add(1)
				}
				lats[i] = float64(time.Since(t0).Microseconds()) / 1000.0
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start).Seconds()
	sort.Float64s(lats)
	rps := float64(total) / elapsed
	fmt.Printf("| %s | `c=%d` | `n=%d` | **%.0f** | %.2f | %.2f | %.2f | %d |\n",
		name, conc, total, rps, pct(lats, 50), pct(lats, 95), pct(lats, 99), errs.Load())
	return rps, pct(lats, 50), pct(lats, 95), pct(lats, 99), errs.Load()
}

func main() {
	var primaryFail atomic.Bool
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if primaryFail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"primary outage"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(mockOpenAIResponse("Raft consensus elects a leader with majority quorum per term."))
	}))
	defer primary.Close()

	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(mockOpenAIResponse("Fallback response served cleanly after primary outage."))
	}))
	defer fallback.Close()

	router := provider.NewRouter([]provider.Provider{
		provider.NewOpenAIProvider("primary", primary.URL, "test-primary"),
		provider.NewOpenAIProvider("fallback", fallback.URL, "test-fallback"),
	})
	semCache := cache.New(true, 5*time.Minute, 0.72, 1000)
	lim := limiter.New(100000, 10000.0)
	st := store.New("")
	srv := server.New(router, semCache, lim, st, nil)

	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()

	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        128,
			MaxIdleConnsPerHost: 128,
			IdleConnTimeout:     30 * time.Second,
		},
	}

	seedBody := []byte(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Explain Raft consensus algorithm"}]}`)
	semBody := []byte(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Please explain the Raft consensus algorithm?"}]}`)
	missBody := []byte(`{"model":"gpt-4o-mini","x_cache_bypass":true,"messages":[{"role":"user","content":"Explain Raft consensus algorithm"}]}`)

	// Warm exact cache entry over real TCP before benchmarking.
	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", bytes.NewReader(seedBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-Key", "lt-tenant")
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		panic(fmt.Sprintf("warm seed failed: %v", err))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	fmt.Println("| Scenario (Live TCP 3-Server) | Concurrency | Requests | RPS | p50 (ms) | p95 (ms) | p99 (ms) | Errors |")
	fmt.Println("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
	runCase("Exact cache hit", gw.URL, seedBody, "lt-tenant", 400, 16, client)
	runCase("Semantic cache hit", gw.URL, semBody, "lt-tenant", 400, 16, client)
	runCase("Upstream proxy miss (healthy)", gw.URL, missBody, "lt-tenant", 400, 16, client)

	primaryFail.Store(true)
	runCase("Primary HTTP 500 failover", gw.URL, missBody, "lt-tenant", 400, 16, client)

	stats := st.Stats(semCache.Len(), router.Names())
	fmt.Printf("\nTotal gateway requests: %d | Cache hits: %d | Failovers: %d | Saved: $%.4f\n",
		stats.TotalRequests, stats.CacheHits, stats.Failovers, stats.TotalSavedUSD)
}
