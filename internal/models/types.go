package models

import "time"

// ChatMessage matches the OpenAI chat completions message schema.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatCompletionRequest matches the OpenAI /v1/chat/completions payload.
type ChatCompletionRequest struct {
	Model         string        `json:"model"`
	Messages      []ChatMessage `json:"messages"`
	Stream        bool          `json:"stream,omitempty"`
	Temperature   *float64      `json:"temperature,omitempty"`
	MaxTokens     int           `json:"max_tokens,omitempty"`
	CacheBypass   bool          `json:"x_cache_bypass,omitempty"`
	SimulateFault string        `json:"x_simulate_fault,omitempty"` // "primary_500" or "primary_429"
}

// Usage reports token counts for a request.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Choice represents one completion choice.
type Choice struct {
	Index        int         `json:"index"`
	Message      ChatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"`
}

// ChatCompletionResponse matches the OpenAI non-streaming response format.
type ChatCompletionResponse struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

// TraceSpan captures one sub-step in a gateway request waterfall.
type TraceSpan struct {
	Name       string `json:"name"`
	Provider   string `json:"provider,omitempty"`
	StartMs    int64  `json:"start_ms"`
	DurationMs int64  `json:"duration_ms"`
	Status     string `json:"status"` // "ok", "miss", "hit", "error", "fallback"
	Detail     string `json:"detail,omitempty"`
}

// Trace records full observability metadata for a single proxied request.
type Trace struct {
	ID              string        `json:"id"`
	CreatedAt       time.Time     `json:"created_at"`
	TenantKey       string        `json:"tenant_key"`
	Model           string        `json:"model"`
	Provider        string        `json:"provider"`
	PromptPreview   string        `json:"prompt_preview"`
	Messages        []ChatMessage `json:"messages"`
	ResponseContent string        `json:"response_content"`
	Stream          bool          `json:"stream"`
	CacheStatus     string        `json:"cache_status"` // "HIT_EXACT", "HIT_SEMANTIC", "MISS", "BYPASS"
	CacheSimilarity float64       `json:"cache_similarity,omitempty"`
	FailoverCount   int           `json:"failover_count"`
	StatusCode      int           `json:"status_code"`
	Error           string        `json:"error,omitempty"`
	Usage           Usage         `json:"usage"`
	CostUSD         float64       `json:"cost_usd"`
	SavedCostUSD    float64       `json:"saved_cost_usd"`
	TTFTMs          int64         `json:"ttft_ms"`
	TotalLatencyMs  int64         `json:"total_latency_ms"`
	Spans           []TraceSpan   `json:"spans"`
}

// TenantBudget tracks rate and spend guardrails per API key prefix.
type TenantBudget struct {
	TenantKey      string  `json:"tenant_key"`
	Label          string  `json:"label"`
	RPMLimit       int     `json:"rpm_limit"`
	RPMUsed        int     `json:"rpm_used"`
	DailyBudgetUSD float64 `json:"daily_budget_usd"`
	DailySpendUSD  float64 `json:"daily_spend_usd"`
	BlockedCount   int64   `json:"blocked_count"`
}

// EvalCase is a golden test case captured from a trace or defined manually.
type EvalCase struct {
	ID                 string        `json:"id"`
	Name               string        `json:"name"`
	SourceTraceID      string        `json:"source_trace_id,omitempty"`
	Messages           []ChatMessage `json:"messages"`
	MustContain        []string      `json:"must_contain,omitempty"`
	RequireValidJSON   bool          `json:"require_valid_json,omitempty"`
	MaxLatencyMs       int64         `json:"max_latency_ms,omitempty"`
	BaselineModel      string        `json:"baseline_model,omitempty"`
	BaselineCostUSD    float64       `json:"baseline_cost_usd,omitempty"`
	BaselineLatencyMs  int64         `json:"baseline_latency_ms,omitempty"`
	CreatedAt          time.Time     `json:"created_at"`
}

// EvalResult records one assertion outcome for an EvalCase replay.
type EvalResult struct {
	CaseID         string   `json:"case_id"`
	CaseName       string   `json:"case_name"`
	Model          string   `json:"model"`
	Provider       string   `json:"provider"`
	Passed         bool     `json:"passed"`
	Checks         []string `json:"checks"`
	Failures       []string `json:"failures,omitempty"`
	LatencyMs      int64    `json:"latency_ms"`
	CostUSD        float64  `json:"cost_usd"`
	LatencyDeltaMs int64    `json:"latency_delta_ms"`
	CostDeltaUSD   float64  `json:"cost_delta_usd"`
	OutputPreview  string   `json:"output_preview"`
}

// EvalRun groups results from replaying golden cases against a candidate model.
type EvalRun struct {
	ID             string       `json:"id"`
	Model          string       `json:"model"`
	CreatedAt      time.Time    `json:"created_at"`
	TotalCases     int          `json:"total_cases"`
	PassedCases    int          `json:"passed_cases"`
	TotalCostUSD   float64      `json:"total_cost_usd"`
	AvgLatencyMs   int64        `json:"avg_latency_ms"`
	Results        []EvalResult `json:"results"`
}

// Stats aggregates live gateway telemetry for the dashboard.
type Stats struct {
	TotalRequests     int64   `json:"total_requests"`
	CacheHits         int64   `json:"cache_hits"`
	CacheHitRate      float64 `json:"cache_hit_rate"`
	CacheEntries      int     `json:"cache_entries"`
	Failovers         int64   `json:"failovers"`
	RateLimited       int64   `json:"rate_limited"`
	TotalSpendUSD     float64 `json:"total_spend_usd"`
	TotalSavedUSD     float64 `json:"total_saved_usd"`
	AvgTTFTMs         int64   `json:"avg_ttft_ms"`
	AvgLatencyMs      int64   `json:"avg_latency_ms"`
	TotalTokens       int64   `json:"total_tokens"`
	ActiveProviders   []string `json:"active_providers"`
}
