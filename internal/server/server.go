package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/cache"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/eval"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/limiter"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/provider"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/store"
)

// Version is reported on /healthz and OpenAPI metadata.
const Version = "1.0.0"

var httpBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0}

type httpMetricKey struct {
	method string
	path   string
	status int
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Server wires the OpenAI-compatible gateway, dashboard REST API, and Prometheus exporter.
type Server struct {
	router         *provider.Router
	cache          *cache.SemanticCache
	limiter        *limiter.Manager
	store          *store.Store
	evals          *eval.Runner
	webFS          fs.FS
	adminAPIKey    string
	allowedOrigins map[string]struct{}
	accessLog      bool
	traceSeq       atomic.Uint64
	reqSeq         atomic.Uint64
	metricsMu      sync.Mutex
	httpTotal      map[httpMetricKey]int64
	httpBuckets    []int64
	httpSum        float64
	httpCount      int64
	mux            *http.ServeMux
}

// New constructs a Server with all routes registered.
func New(
	router *provider.Router,
	semCache *cache.SemanticCache,
	lim *limiter.Manager,
	st *store.Store,
	webFS fs.FS,
) *Server {
	s := &Server{
		router:         router,
		cache:          semCache,
		limiter:        lim,
		store:          st,
		evals:          eval.NewRunner(router),
		webFS:          webFS,
		allowedOrigins: make(map[string]struct{}),
		httpTotal:      make(map[httpMetricKey]int64),
		httpBuckets:    make([]int64, len(httpBuckets)),
		mux:            http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// SetAccessLog enables structured JSON access logging per request.
func (s *Server) SetAccessLog(enabled bool) {
	s.accessLog = enabled
}

// SetAuth configures optional admin API key protection and explicit CORS origins.
func (s *Server) SetAuth(adminAPIKey string, allowedOrigins []string) {
	s.adminAPIKey = strings.TrimSpace(adminAPIKey)
	s.allowedOrigins = make(map[string]struct{}, len(allowedOrigins))
	for _, o := range allowedOrigins {
		if trimmed := strings.TrimSpace(o); trimmed != "" {
			s.allowedOrigins[trimmed] = struct{}{}
		}
	}
}

// Handler returns the root HTTP handler with allowlisted CORS, request IDs, and HTTP metrics.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = fmt.Sprintf("req-%d-%d", started.UnixNano(), s.reqSeq.Add(1))
		}
		w.Header().Set("X-Request-Id", reqID)

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			dur := time.Since(started)
			path := normalizeMetricPath(r.URL.Path)
			s.observeHTTP(r.Method, path, rec.status, dur.Seconds())
			if s.accessLog {
				entry, _ := json.Marshal(map[string]any{
					"ts":          started.UTC().Format(time.RFC3339Nano),
					"request_id":  reqID,
					"method":      r.Method,
					"path":        path,
					"status":      rec.status,
					"duration_ms": float64(dur.Microseconds()) / 1000.0,
				})
				log.Println(string(entry))
			}
		}()

		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" {
			if _, ok := s.allowedOrigins[origin]; ok {
				rec.Header().Set("Access-Control-Allow-Origin", origin)
				rec.Header().Set("Vary", "Origin")
				rec.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				rec.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Tenant-Key, X-Admin-Key, X-Request-Id")
				if r.Method == http.MethodOptions {
					rec.WriteHeader(http.StatusNoContent)
					return
				}
			} else if r.Method == http.MethodOptions {
				rec.WriteHeader(http.StatusForbidden)
				return
			}
		} else if r.Method == http.MethodOptions {
			rec.WriteHeader(http.StatusNoContent)
			return
		}
		s.mux.ServeHTTP(rec, r)
	})
}

func (s *Server) observeHTTP(method, path string, status int, durS float64) {
	s.metricsMu.Lock()
	defer s.metricsMu.Unlock()
	k := httpMetricKey{method: method, path: path, status: status}
	s.httpTotal[k]++
	for i, b := range httpBuckets {
		if durS <= b {
			s.httpBuckets[i]++
		}
	}
	s.httpSum += durS
	s.httpCount++
}

func normalizeMetricPath(p string) string {
	switch {
	case strings.HasPrefix(p, "/assets/"):
		return "/assets/*"
	case strings.HasPrefix(p, "/api/traces/") && strings.HasSuffix(p, "/promote"):
		return "/api/traces/:id/promote"
	default:
		return p
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.adminAPIKey == "" {
			next(w, r)
			return
		}
		candidate := strings.TrimSpace(r.Header.Get("X-Admin-Key"))
		if candidate == "" {
			auth := strings.TrimSpace(r.Header.Get("Authorization"))
			if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
				candidate = strings.TrimSpace(auth[7:])
			}
		}
		if len(candidate) != len(s.adminAPIKey) || subtle.ConstantTimeCompare([]byte(candidate), []byte(s.adminAPIKey)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"message": "admin API key required"}})
			return
		}
		next(w, r)
	}
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /metrics", s.requireAdmin(s.handleMetrics))
	s.mux.HandleFunc("GET /v1/models", s.handleModels)
	s.mux.HandleFunc("POST /v1/chat/completions", s.handleChatCompletions)

	s.mux.HandleFunc("GET /api/stats", s.requireAdmin(s.handleStats))
	s.mux.HandleFunc("GET /api/traces", s.requireAdmin(s.handleListTraces))
	s.mux.HandleFunc("POST /api/traces/{id}/promote", s.requireAdmin(s.handlePromoteTrace))
	s.mux.HandleFunc("GET /api/budgets", s.requireAdmin(s.handleListBudgets))
	s.mux.HandleFunc("PUT /api/budgets", s.requireAdmin(s.handleUpdateBudget))
	s.mux.HandleFunc("POST /api/cache/clear", s.requireAdmin(s.handleClearCache))
	s.mux.HandleFunc("GET /api/evals", s.requireAdmin(s.handleListEvals))
	s.mux.HandleFunc("POST /api/evals", s.requireAdmin(s.handleCreateEval))
	s.mux.HandleFunc("POST /api/evals/run", s.requireAdmin(s.handleRunEvals))

	if s.webFS != nil {
		fileServer := http.FileServer(http.FS(s.webFS))
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/v1/") {
				http.NotFound(w, r)
				return
			}
			clean := strings.TrimPrefix(r.URL.Path, "/")
			if clean == "" {
				fileServer.ServeHTTP(w, r)
				return
			}
			if _, err := fs.Stat(s.webFS, clean); err == nil {
				fileServer.ServeHTTP(w, r)
				return
			}
			// SPA fallback to index.html
			r.URL.Path = "/"
			fileServer.ServeHTTP(w, r)
		})
	} else {
		s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" {
				http.NotFound(w, r)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"service":   "llm-gateway-and-eval-proxy",
				"endpoints": []string{"/v1/chat/completions", "/v1/models", "/api/stats", "/api/traces", "/api/evals", "/metrics", "/healthz"},
			})
		})
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"version":   Version,
		"providers": s.router.Names(),
		"cacheSize": s.cache.Len(),
	})
}

func (s *Server) handleModels(w http.ResponseWriter, _ *http.Request) {
	now := time.Now().Unix()
	ids := []string{"gpt-4o", "gpt-4o-mini", "claude-sonnet", "gemini-flash", "mock-fast", "mock-accurate"}
	data := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		data = append(data, map[string]any{
			"id":       id,
			"object":   "model",
			"created":  now,
			"owned_by": "llm-gateway",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req models.ChatCompletionRequest
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "invalid JSON request body"}})
		return
	}
	if len(req.Messages) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "messages must be non-empty"}})
		return
	}
	if req.Model == "" {
		req.Model = "gpt-4o-mini"
	}

	tenantKey := extractTenantKey(r)
	traceID := fmt.Sprintf("tr-%d-%d", started.UnixNano(), s.traceSeq.Add(1))
	promptPreview := lastUserMessage(req.Messages)
	spans := make([]models.TraceSpan, 0, 4)

	// 1. Rate-limit & atomic daily USD budget reservation.
	estPromptTok := 0
	for _, m := range req.Messages {
		estPromptTok += provider.EstimateTokens(m.Content)
	}
	estCompTok := req.MaxTokens
	if estCompTok <= 0 {
		estCompTok = 256
	}
	reservedUSD := provider.EstimateCostUSD(req.Model, estPromptTok, estCompTok)

	limStart := time.Now()
	decision := s.limiter.CheckAndReserve(tenantKey, reservedUSD)
	limStatus := "ok"
	if !decision.Allowed {
		limStatus = "error"
	}
	spans = append(spans, models.TraceSpan{
		Name:       "budget_guard",
		StartMs:    0,
		DurationMs: time.Since(limStart).Milliseconds(),
		Status:     limStatus,
		Detail:     decision.Reason,
	})
	if !decision.Allowed {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", decision.RetryAfterSec))
		s.store.AddTrace(models.Trace{
			ID:             traceID,
			CreatedAt:      started.UTC(),
			TenantKey:      tenantKey,
			Model:          req.Model,
			PromptPreview:  promptPreview,
			Messages:       req.Messages,
			Stream:         req.Stream,
			CacheStatus:    "BYPASS",
			StatusCode:     decision.StatusCode,
			Error:          decision.Reason,
			TotalLatencyMs: time.Since(started).Milliseconds(),
			Spans:          spans,
		})
		writeJSON(w, decision.StatusCode, map[string]any{"error": map[string]any{"message": decision.Reason, "type": "rate_limit_error"}})
		return
	}

	settled := false
	settle := func(actualUSD float64) {
		if !settled {
			settled = true
			s.limiter.SettleSpend(tenantKey, reservedUSD, actualUSD)
		}
	}
	defer func() {
		settle(0)
	}()

	// 2. Tenant-isolated semantic cache lookup (bypassed on explicit bypass or fault injection).
	bypassCache := req.CacheBypass || req.SimulateFault != ""
	cacheScope := cache.CacheScope{
		Tenant:      tenantKey,
		Model:       req.Model,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
	}
	cacheOffset := time.Since(started).Milliseconds()
	cacheStart := time.Now()
	var hit cache.LookupResult
	if bypassCache {
		hit = cache.LookupResult{Hit: false, Status: "BYPASS"}
	} else {
		hit = s.cache.Lookup(cacheScope, req.Messages)
	}
	cacheSpanStatus := "miss"
	detail := "no match"
	if bypassCache && req.SimulateFault != "" {
		detail = "bypassed for fault simulation"
	} else if hit.Hit {
		cacheSpanStatus = "hit"
		detail = fmt.Sprintf("%s (sim %.2f)", hit.Status, hit.Similarity)
	}
	spans = append(spans, models.TraceSpan{
		Name:       "semantic_cache",
		StartMs:    cacheOffset,
		DurationMs: time.Since(cacheStart).Milliseconds(),
		Status:     cacheSpanStatus,
		Detail:     detail,
	})

	if hit.Hit {
		settle(0)
		w.Header().Set("X-Gateway-Cache", hit.Status)
		w.Header().Set("X-Gateway-Trace-ID", traceID)
		content := ""
		if len(hit.Response.Choices) > 0 {
			content = hit.Response.Choices[0].Message.Content
		}
		if req.Stream {
			streamCachedSSE(w, req.Model, content)
		} else {
			writeJSON(w, http.StatusOK, hit.Response)
		}
		totalMs := time.Since(started).Milliseconds()
		s.store.AddTrace(models.Trace{
			ID:              traceID,
			CreatedAt:       started.UTC(),
			TenantKey:       tenantKey,
			Model:           req.Model,
			Provider:        "semantic-cache",
			PromptPreview:   promptPreview,
			Messages:        req.Messages,
			ResponseContent: content,
			Stream:          req.Stream,
			CacheStatus:     hit.Status,
			CacheSimilarity: hit.Similarity,
			StatusCode:      http.StatusOK,
			Usage:           hit.Response.Usage,
			CostUSD:         0,
			SavedCostUSD:    hit.CostUSD,
			TTFTMs:          totalMs,
			TotalLatencyMs:  totalMs,
			Spans:           spans,
		})
		return
	}

	// 3. Upstream routing with automatic failover.
	baseMs := time.Since(started).Milliseconds()
	if req.Stream {
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{"message": "streaming unsupported"}})
			return
		}

		// Defer SSE 200 headers until the first token arrives so pre-token upstream failures return HTTP 502.
		headersSent := false
		var full strings.Builder
		usage, provName, failovers, ttft, upSpans, err := s.router.StreamWithFailover(
			r.Context(),
			req,
			baseMs,
			func(chunk string) error {
				if !headersSent {
					w.Header().Set("Content-Type", "text/event-stream")
					w.Header().Set("Cache-Control", "no-cache")
					w.Header().Set("Connection", "keep-alive")
					w.Header().Set("X-Gateway-Cache", hit.Status)
					w.Header().Set("X-Gateway-Trace-ID", traceID)
					headersSent = true
				}
				full.WriteString(chunk)
				payload := map[string]any{
					"id":      traceID,
					"object":  "chat.completion.chunk",
					"created": started.Unix(),
					"model":   req.Model,
					"choices": []map[string]any{{
						"index": 0,
						"delta": map[string]string{"content": chunk},
					}},
				}
				b, _ := json.Marshal(payload)
				_, wErr := fmt.Fprintf(w, "data: %s\n\n", b)
				if wErr != nil {
					return wErr
				}
				flusher.Flush()
				return nil
			},
		)
		spans = append(spans, upSpans...)
		cost := provider.EstimateCostUSD(req.Model, usage.PromptTokens, usage.CompletionTokens)
		if err != nil {
			settle(cost)
			s.store.AddTrace(models.Trace{
				ID:             traceID,
				CreatedAt:      started.UTC(),
				TenantKey:      tenantKey,
				Model:          req.Model,
				Provider:       provName,
				PromptPreview:  promptPreview,
				Messages:       req.Messages,
				Stream:         true,
				CacheStatus:    hit.Status,
				FailoverCount:  failovers,
				StatusCode:     http.StatusBadGateway,
				Error:          err.Error(),
				TotalLatencyMs: time.Since(started).Milliseconds(),
				Spans:          spans,
			})
			if !headersSent {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error(), "type": "upstream_error"}})
				return
			}
			errPayload, _ := json.Marshal(map[string]any{"error": map[string]any{"message": err.Error(), "type": "upstream_error"}})
			_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\ndata: [DONE]\n\n", errPayload)
			flusher.Flush()
			return
		}
		if !headersSent {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			w.Header().Set("X-Gateway-Cache", hit.Status)
			w.Header().Set("X-Gateway-Trace-ID", traceID)
		}
		_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
		flusher.Flush()

		settle(cost)
		content := full.String()
		cachedResp := models.ChatCompletionResponse{
			ID:      traceID,
			Object:  "chat.completion",
			Created: started.Unix(),
			Model:   req.Model,
			Choices: []models.Choice{{
				Index:        0,
				Message:      models.ChatMessage{Role: "assistant", Content: content},
				FinishReason: "stop",
			}},
			Usage: usage,
		}
		if !bypassCache {
			s.cache.Store(cacheScope, req.Messages, cachedResp, cost)
		}
		s.store.AddTrace(models.Trace{
			ID:              traceID,
			CreatedAt:       started.UTC(),
			TenantKey:       tenantKey,
			Model:           req.Model,
			Provider:        provName,
			PromptPreview:   promptPreview,
			Messages:        req.Messages,
			ResponseContent: content,
			Stream:          true,
			CacheStatus:     hit.Status,
			FailoverCount:   failovers,
			StatusCode:      http.StatusOK,
			Usage:           usage,
			CostUSD:         cost,
			TTFTMs:          ttft,
			TotalLatencyMs:  time.Since(started).Milliseconds(),
			Spans:           spans,
		})
		return
	}

	// Non-streaming path.
	resp, provName, failovers, upSpans, err := s.router.CompleteWithFailover(r.Context(), req, baseMs)
	spans = append(spans, upSpans...)
	if err != nil {
		settle(0)
		s.store.AddTrace(models.Trace{
			ID:             traceID,
			CreatedAt:      started.UTC(),
			TenantKey:      tenantKey,
			Model:          req.Model,
			Provider:       provName,
			PromptPreview:  promptPreview,
			Messages:       req.Messages,
			CacheStatus:    hit.Status,
			FailoverCount:  failovers,
			StatusCode:     http.StatusBadGateway,
			Error:          err.Error(),
			TotalLatencyMs: time.Since(started).Milliseconds(),
			Spans:          spans,
		})
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": err.Error()}})
		return
	}

	cost := provider.EstimateCostUSD(req.Model, resp.Usage.PromptTokens, resp.Usage.CompletionTokens)
	settle(cost)
	if !bypassCache {
		s.cache.Store(cacheScope, req.Messages, resp, cost)
	}
	content := ""
	if len(resp.Choices) > 0 {
		content = resp.Choices[0].Message.Content
	}
	totalMs := time.Since(started).Milliseconds()
	w.Header().Set("X-Gateway-Cache", hit.Status)
	w.Header().Set("X-Gateway-Provider", provName)
	w.Header().Set("X-Gateway-Trace-ID", traceID)
	writeJSON(w, http.StatusOK, resp)

	s.store.AddTrace(models.Trace{
		ID:              traceID,
		CreatedAt:       started.UTC(),
		TenantKey:       tenantKey,
		Model:           req.Model,
		Provider:        provName,
		PromptPreview:   promptPreview,
		Messages:        req.Messages,
		ResponseContent: content,
		Stream:          false,
		CacheStatus:     hit.Status,
		FailoverCount:   failovers,
		StatusCode:      http.StatusOK,
		Usage:           resp.Usage,
		CostUSD:         cost,
		TTFTMs:          totalMs,
		TotalLatencyMs:  totalMs,
		Spans:           spans,
	})
}

func (s *Server) handleStats(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.store.Stats(s.cache.Len(), s.router.Names()))
}

func (s *Server) handleListTraces(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": s.store.ListTraces(50)})
}

func (s *Server) handlePromoteTrace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tr, ok := s.store.GetTrace(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "trace not found"})
		return
	}
	var body struct {
		Name             string   `json:"name"`
		MustContain      []string `json:"must_contain"`
		RequireValidJSON bool     `json:"require_valid_json"`
		MaxLatencyMs     int64    `json:"max_latency_ms"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
		return
	}
	if body.Name == "" {
		body.Name = truncateText(tr.PromptPreview, 42)
	}
	if body.MaxLatencyMs <= 0 {
		body.MaxLatencyMs = 2000
	}
	ec := models.EvalCase{
		ID:                fmt.Sprintf("eval-%d", time.Now().UnixNano()),
		Name:              body.Name,
		SourceTraceID:     tr.ID,
		Messages:          tr.Messages,
		MustContain:       body.MustContain,
		RequireValidJSON:  body.RequireValidJSON,
		MaxLatencyMs:      body.MaxLatencyMs,
		BaselineModel:     tr.Model,
		BaselineCostUSD:   tr.CostUSD,
		BaselineLatencyMs: tr.TotalLatencyMs,
		CreatedAt:         time.Now().UTC(),
	}
	s.store.AddEvalCase(ec)
	writeJSON(w, http.StatusCreated, ec)
}

func (s *Server) handleListBudgets(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": s.limiter.List()})
}

func (s *Server) handleUpdateBudget(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TenantKey      string  `json:"tenant_key"`
		Label          string  `json:"label"`
		RPMLimit       int     `json:"rpm_limit"`
		DailyBudgetUSD float64 `json:"daily_budget_usd"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.TenantKey) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "tenant_key is required"})
		return
	}
	updated := s.limiter.UpdatePolicy(body.TenantKey, body.Label, body.RPMLimit, body.DailyBudgetUSD)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleClearCache(w http.ResponseWriter, _ *http.Request) {
	s.cache.Clear()
	writeJSON(w, http.StatusOK, map[string]any{"status": "cleared"})
}

func (s *Server) handleListEvals(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"cases": s.store.ListEvalCases(),
		"runs":  s.store.ListEvalRuns(),
	})
}

func (s *Server) handleCreateEval(w http.ResponseWriter, r *http.Request) {
	var ec models.EvalCase
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&ec); err != nil || len(ec.Messages) == 0 || ec.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "name and messages are required"})
		return
	}
	ec.ID = fmt.Sprintf("eval-%d-%d", time.Now().UnixNano(), s.traceSeq.Add(1))
	ec.CreatedAt = time.Now().UTC()
	s.store.AddEvalCase(ec)
	writeJSON(w, http.StatusCreated, ec)
}

func (s *Server) handleRunEvals(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model string `json:"model"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
		return
	}
	if body.Model == "" {
		body.Model = "gpt-4o-mini"
	}
	cases := s.store.ListEvalCases()
	run := s.evals.Run(r.Context(), body.Model, cases)
	s.store.AddEvalRun(run)
	writeJSON(w, http.StatusOK, run)
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	st := s.store.Stats(s.cache.Len(), s.router.Names())
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = fmt.Fprintf(w, "# HELP gateway_requests_total Total LLM gateway requests processed.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_requests_total counter\n")
	_, _ = fmt.Fprintf(w, "gateway_requests_total %d\n", st.TotalRequests)
	_, _ = fmt.Fprintf(w, "# HELP gateway_cache_hits_total Total exact and semantic cache hits.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_cache_hits_total counter\n")
	_, _ = fmt.Fprintf(w, "gateway_cache_hits_total %d\n", st.CacheHits)
	_, _ = fmt.Fprintf(w, "# HELP gateway_cache_entries Active entries in semantic cache.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_cache_entries gauge\n")
	_, _ = fmt.Fprintf(w, "gateway_cache_entries %d\n", st.CacheEntries)
	_, _ = fmt.Fprintf(w, "# HELP gateway_failovers_total Total automatic upstream provider failovers.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_failovers_total counter\n")
	_, _ = fmt.Fprintf(w, "gateway_failovers_total %d\n", st.Failovers)
	_, _ = fmt.Fprintf(w, "# HELP gateway_rate_limited_total Requests blocked by RPM or USD budget.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_rate_limited_total counter\n")
	_, _ = fmt.Fprintf(w, "gateway_rate_limited_total %d\n", st.RateLimited)
	_, _ = fmt.Fprintf(w, "# HELP gateway_cost_usd_total Total upstream LLM spend in USD.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_cost_usd_total counter\n")
	_, _ = fmt.Fprintf(w, "gateway_cost_usd_total %.6f\n", st.TotalSpendUSD)
	_, _ = fmt.Fprintf(w, "# HELP gateway_saved_usd_total Estimated USD saved via semantic caching.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_saved_usd_total counter\n")
	_, _ = fmt.Fprintf(w, "gateway_saved_usd_total %.6f\n", st.TotalSavedUSD)
	_, _ = fmt.Fprintf(w, "# HELP gateway_avg_ttft_ms Average time-to-first-token in milliseconds.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_avg_ttft_ms gauge\n")
	_, _ = fmt.Fprintf(w, "gateway_avg_ttft_ms %d\n", st.AvgTTFTMs)

	s.metricsMu.Lock()
	keys := make([]httpMetricKey, 0, len(s.httpTotal))
	for k := range s.httpTotal {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].method != keys[j].method {
			return keys[i].method < keys[j].method
		}
		if keys[i].path != keys[j].path {
			return keys[i].path < keys[j].path
		}
		return keys[i].status < keys[j].status
	})
	_, _ = fmt.Fprintf(w, "# HELP gateway_http_requests_total Total HTTP requests handled by the gateway.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_http_requests_total counter\n")
	for _, k := range keys {
		_, _ = fmt.Fprintf(w, "gateway_http_requests_total{method=%q,path=%q,status=\"%d\"} %d\n", k.method, k.path, k.status, s.httpTotal[k])
	}
	_, _ = fmt.Fprintf(w, "# HELP gateway_http_duration_seconds HTTP request latency histogram.\n")
	_, _ = fmt.Fprintf(w, "# TYPE gateway_http_duration_seconds histogram\n")
	for i, b := range httpBuckets {
		_, _ = fmt.Fprintf(w, "gateway_http_duration_seconds_bucket{le=\"%g\"} %d\n", b, s.httpBuckets[i])
	}
	_, _ = fmt.Fprintf(w, "gateway_http_duration_seconds_bucket{le=\"+Inf\"} %d\n", s.httpCount)
	_, _ = fmt.Fprintf(w, "gateway_http_duration_seconds_sum %.6f\n", s.httpSum)
	_, _ = fmt.Fprintf(w, "gateway_http_duration_seconds_count %d\n", s.httpCount)
	s.metricsMu.Unlock()
}

func extractTenantKey(r *http.Request) string {
	// Derive tenant identity from Authorization: Bearer first so authenticated callers
	// cannot override their quota bucket via a spoofed X-Tenant-Key header.
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		raw := strings.TrimSpace(auth[7:])
		if raw != "" {
			sum := sha256.Sum256([]byte(raw))
			return "key-" + hex.EncodeToString(sum[:4])
		}
	}
	if explicit := strings.TrimSpace(r.Header.Get("X-Tenant-Key")); explicit != "" {
		return explicit
	}
	return "demo-default"
}

func lastUserMessage(msgs []models.ChatMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return truncateText(msgs[i].Content, 120)
		}
	}
	return truncateText(msgs[0].Content, 120)
}

func truncateText(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

func streamCachedSSE(w http.ResponseWriter, model, content string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"content": content})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	payload := map[string]any{
		"object": "chat.completion.chunk",
		"model":  model,
		"choices": []map[string]any{{
			"index": 0,
			"delta": map[string]string{"content": content},
		}},
	}
	b, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", b)
	flusher.Flush()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
