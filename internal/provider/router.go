package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

// Router routes requests across an ordered failover chain of providers.
type Router struct {
	chain []Provider
}

// NewRouter constructs a provider failover chain.
func NewRouter(chain []Provider) *Router {
	if len(chain) == 0 {
		chain = []Provider{
			NewMockProvider("mock-primary", 20*time.Millisecond),
			NewMockProvider("mock-fallback", 10*time.Millisecond),
		}
	}
	return &Router{chain: chain}
}

// Names returns ordered provider identifiers.
func (r *Router) Names() []string {
	out := make([]string, 0, len(r.chain))
	for _, p := range r.chain {
		out = append(out, p.Name())
	}
	return out
}

// CompleteWithFailover attempts each provider in order until one succeeds.
func (r *Router) CompleteWithFailover(
	ctx context.Context,
	req models.ChatCompletionRequest,
	baseMs int64,
) (models.ChatCompletionResponse, string, int, []models.TraceSpan, error) {
	var spans []models.TraceSpan
	var lastErr error
	failovers := 0

	for i, p := range r.chain {
		start := time.Now()
		if i == 0 && (req.SimulateFault == "primary_500" || req.SimulateFault == "primary_429") {
			code := "500 Internal Server Error"
			if req.SimulateFault == "primary_429" {
				code = "429 Rate Limit Exceeded"
			}
			lastErr = fmt.Errorf("simulated upstream failure: %s", code)
			spans = append(spans, models.TraceSpan{
				Name:       "upstream_call",
				Provider:   p.Name(),
				StartMs:    baseMs,
				DurationMs: 12,
				Status:     "error",
				Detail:     lastErr.Error(),
			})
			if i < len(r.chain)-1 {
				failovers++
			}
			continue
		}

		resp, err := p.Complete(ctx, req)
		dur := time.Since(start).Milliseconds()
		if err != nil {
			lastErr = err
			spans = append(spans, models.TraceSpan{
				Name:       "upstream_call",
				Provider:   p.Name(),
				StartMs:    baseMs,
				DurationMs: dur,
				Status:     "error",
				Detail:     err.Error(),
			})
			if i < len(r.chain)-1 {
				failovers++
			}
			baseMs += dur
			continue
		}
		status := "ok"
		if failovers > 0 {
			status = "fallback"
		}
		spans = append(spans, models.TraceSpan{
			Name:       "upstream_call",
			Provider:   p.Name(),
			StartMs:    baseMs,
			DurationMs: dur,
			Status:     status,
		})
		return resp, p.Name(), failovers, spans, nil
	}

	if lastErr == nil {
		lastErr = errors.New("no providers available")
	}
	return models.ChatCompletionResponse{}, "", failovers, spans, lastErr
}

// StreamWithFailover attempts providers until streaming begins (first token or completion).
func (r *Router) StreamWithFailover(
	ctx context.Context,
	req models.ChatCompletionRequest,
	baseMs int64,
	onToken func(chunk string) error,
) (models.Usage, string, int, int64, []models.TraceSpan, error) {
	var spans []models.TraceSpan
	var lastErr error
	failovers := 0

	for i, p := range r.chain {
		start := time.Now()
		if i == 0 && (req.SimulateFault == "primary_500" || req.SimulateFault == "primary_429") {
			code := "500 Internal Server Error"
			if req.SimulateFault == "primary_429" {
				code = "429 Rate Limit Exceeded"
			}
			lastErr = fmt.Errorf("simulated upstream failure: %s", code)
			spans = append(spans, models.TraceSpan{
				Name:       "upstream_stream",
				Provider:   p.Name(),
				StartMs:    baseMs,
				DurationMs: 12,
				Status:     "error",
				Detail:     lastErr.Error(),
			})
			if i < len(r.chain)-1 {
				failovers++
			}
			continue
		}

		var ttft int64
		emitted := false
		usage, err := p.Stream(ctx, req, func(chunk string) error {
			if !emitted {
				emitted = true
				ttft = time.Since(start).Milliseconds()
			}
			return onToken(chunk)
		})
		dur := time.Since(start).Milliseconds()
		if err != nil {
			lastErr = err
			spans = append(spans, models.TraceSpan{
				Name:       "upstream_stream",
				Provider:   p.Name(),
				StartMs:    baseMs,
				DurationMs: dur,
				Status:     "error",
				Detail:     err.Error(),
			})
			if !emitted && i < len(r.chain)-1 {
				failovers++
				baseMs += dur
				continue
			}
			return models.Usage{}, p.Name(), failovers, ttft, spans, err
		}
		status := "ok"
		if failovers > 0 {
			status = "fallback"
		}
		spans = append(spans, models.TraceSpan{
			Name:       "upstream_stream",
			Provider:   p.Name(),
			StartMs:    baseMs,
			DurationMs: dur,
			Status:     status,
			Detail:     fmt.Sprintf("TTFT %dms", ttft),
		})
		return usage, p.Name(), failovers, ttft, spans, nil
	}

	if lastErr == nil {
		lastErr = errors.New("no providers available")
	}
	return models.Usage{}, "", failovers, 0, spans, lastErr
}
