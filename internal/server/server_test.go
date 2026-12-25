package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/cache"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/limiter"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/provider"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/store"
)

func newTestServer(rpm int, budget float64) *Server {
	router := provider.NewRouter([]provider.Provider{
		provider.NewMockProvider("mock-primary", 1*time.Millisecond),
		provider.NewMockProvider("mock-fallback", 1*time.Millisecond),
	})
	semCache := cache.New(true, 5*time.Minute, 0.72, 100)
	lim := limiter.New(rpm, budget)
	st := store.New("")
	return New(router, semCache, lim, st, nil)
}

func postChat(t *testing.T, h http.Handler, tenant string, req models.ChatCompletionRequest) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(req)
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(b))
	httpReq.Header.Set("Content-Type", "application/json")
	if tenant != "" {
		httpReq.Header.Set("X-Tenant-Key", tenant)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httpReq)
	return rr
}

func TestExactAndSemanticCacheHits(t *testing.T) {
	srv := newTestServer(50, 5.0)
	h := srv.Handler()

	// 1. Cold miss
	r1 := postChat(t, h, "team-a", models.ChatCompletionRequest{
		Model:    "gpt-4o-mini",
		Messages: []models.ChatMessage{{Role: "user", Content: "Explain Raft consensus algorithm"}},
	})
	if r1.Code != http.StatusOK || r1.Header().Get("X-Gateway-Cache") != "MISS" {
		t.Fatalf("expected 200 MISS, got %d %q", r1.Code, r1.Header().Get("X-Gateway-Cache"))
	}

	// 2. Exact hit
	r2 := postChat(t, h, "team-a", models.ChatCompletionRequest{
		Model:    "gpt-4o-mini",
		Messages: []models.ChatMessage{{Role: "user", Content: "Explain Raft consensus algorithm"}},
	})
	if r2.Header().Get("X-Gateway-Cache") != "HIT_EXACT" {
		t.Fatalf("expected HIT_EXACT, got %q", r2.Header().Get("X-Gateway-Cache"))
	}

	// 3. Paraphrased semantic hit
	r3 := postChat(t, h, "team-a", models.ChatCompletionRequest{
		Model:    "gpt-4o-mini",
		Messages: []models.ChatMessage{{Role: "user", Content: "Please explain the Raft consensus algorithm?"}},
	})
	if r3.Header().Get("X-Gateway-Cache") != "HIT_SEMANTIC" {
		t.Fatalf("expected HIT_SEMANTIC, got %q", r3.Header().Get("X-Gateway-Cache"))
	}
}

func TestAutomaticFailoverAndPrometheusMetrics(t *testing.T) {
	srv := newTestServer(50, 5.0)
	h := srv.Handler()

	rr := postChat(t, h, "team-b", models.ChatCompletionRequest{
		Model:         "gpt-4o-mini",
		Messages:      []models.ChatMessage{{Role: "user", Content: "What is transactional outbox?"}},
		SimulateFault: "primary_500",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("expected failover 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-Gateway-Provider") != "mock-fallback" {
		t.Fatalf("expected mock-fallback, got %q", rr.Header().Get("X-Gateway-Provider"))
	}

	mReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	mRes := httptest.NewRecorder()
	h.ServeHTTP(mRes, mReq)
	body := mRes.Body.String()
	if !strings.Contains(body, "gateway_failovers_total 1") {
		t.Fatalf("expected failover counter in /metrics, got:\n%s", body)
	}
}

func TestSSEStreamingPassthrough(t *testing.T) {
	srv := newTestServer(50, 5.0)
	h := srv.Handler()

	rr := postChat(t, h, "stream-team", models.ChatCompletionRequest{
		Model:    "gpt-4o-mini",
		Messages: []models.ChatMessage{{Role: "user", Content: "Explain Redis semantic caching"}},
		Stream:   true,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 SSE, got %d", rr.Code)
	}
	if !strings.Contains(rr.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream content type, got %q", rr.Header().Get("Content-Type"))
	}
	if !strings.Contains(rr.Body.String(), "[DONE]") {
		t.Fatalf("expected [DONE] sentinel in SSE body")
	}
}

func TestPerTenantRateLimitReturns429(t *testing.T) {
	srv := newTestServer(2, 5.0)
	h := srv.Handler()

	for i := 0; i < 2; i++ {
		rr := postChat(t, h, "tight-tenant", models.ChatCompletionRequest{
			Model:       "gpt-4o-mini",
			Messages:    []models.ChatMessage{{Role: "user", Content: "hello"}},
			CacheBypass: true,
		})
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d should succeed, got %d", i+1, rr.Code)
		}
	}
	blocked := postChat(t, h, "tight-tenant", models.ChatCompletionRequest{
		Model:       "gpt-4o-mini",
		Messages:    []models.ChatMessage{{Role: "user", Content: "hello again"}},
		CacheBypass: true,
	})
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", blocked.Code)
	}
	if blocked.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429")
	}
}

func TestEvalReplayAndTracePromotion(t *testing.T) {
	srv := newTestServer(50, 5.0)
	h := srv.Handler()

	// Create a trace and promote it to a golden eval case.
	r := postChat(t, h, "eval-team", models.ChatCompletionRequest{
		Model:    "gpt-4o",
		Messages: []models.ChatMessage{{Role: "user", Content: "Return JSON health check"}},
	})
	traceID := r.Header().Get("X-Gateway-Trace-ID")
	if traceID == "" {
		t.Fatal("missing X-Gateway-Trace-ID header")
	}

	promReq := httptest.NewRequest(http.MethodPost, "/api/traces/"+traceID+"/promote", bytes.NewReader([]byte(`{"name":"JSON smoke","require_valid_json":true}`)))
	promRes := httptest.NewRecorder()
	h.ServeHTTP(promRes, promReq)
	if promRes.Code != http.StatusCreated {
		t.Fatalf("expected 201 promote, got %d: %s", promRes.Code, promRes.Body.String())
	}

	// Run golden eval suite against gpt-4o-mini.
	runReq := httptest.NewRequest(http.MethodPost, "/api/evals/run", bytes.NewReader([]byte(`{"model":"gpt-4o-mini"}`)))
	runRes := httptest.NewRecorder()
	h.ServeHTTP(runRes, runReq)
	if runRes.Code != http.StatusOK {
		t.Fatalf("expected 200 eval run, got %d", runRes.Code)
	}
	var run models.EvalRun
	if err := json.Unmarshal(runRes.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode eval run: %v", err)
	}
	if run.TotalCases < 3 || run.PassedCases != run.TotalCases {
		t.Fatalf("expected all %d eval cases to pass, passed %d", run.TotalCases, run.PassedCases)
	}
}

func TestConcurrentRequestsRaceFree(t *testing.T) {
	srv := newTestServer(200, 10.0)
	h := srv.Handler()
	done := make(chan struct{}, 16)
	for i := 0; i < 16; i++ {
		go func(id int) {
			defer func() { done <- struct{}{} }()
			_ = postChat(t, h, "conc-tenant", models.ChatCompletionRequest{
				Model:    "gpt-4o-mini",
				Messages: []models.ChatMessage{{Role: "user", Content: "Explain Kubernetes HPA autoscaling"}},
			})
		}(i)
	}
	for i := 0; i < 16; i++ {
		<-done
	}
}
