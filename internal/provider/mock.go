package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

// Provider abstracts a sync or streaming chat-completion backend.
type Provider interface {
	Name() string
	Complete(ctx context.Context, req models.ChatCompletionRequest) (models.ChatCompletionResponse, error)
	Stream(ctx context.Context, req models.ChatCompletionRequest, onToken func(chunk string) error) (models.Usage, error)
}

// MockProvider serves realistic deterministic responses so the gateway, cache,
// failover, streaming, and eval suite all work with zero paid API keys.
type MockProvider struct {
	name       string
	chunkDelay time.Duration
	failErr    error
}

// NewMockProvider creates a mock provider with configurable latency.
func NewMockProvider(name string, chunkDelay time.Duration) *MockProvider {
	return &MockProvider{name: name, chunkDelay: chunkDelay}
}

func (m *MockProvider) Name() string { return m.name }

func (m *MockProvider) Complete(ctx context.Context, req models.ChatCompletionRequest) (models.ChatCompletionResponse, error) {
	if m.failErr != nil {
		return models.ChatCompletionResponse{}, m.failErr
	}
	if err := sleepCtx(ctx, m.chunkDelay*2); err != nil {
		return models.ChatCompletionResponse{}, err
	}
	reply := generateMockReply(m.name, req)
	promptTok := countPromptTokens(req.Messages)
	compTok := EstimateTokens(reply)
	return models.ChatCompletionResponse{
		ID:      fmt.Sprintf("chatcmpl-%s-%d", m.name, time.Now().UnixNano()),
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   req.Model,
		Choices: []models.Choice{{
			Index:        0,
			Message:      models.ChatMessage{Role: "assistant", Content: reply},
			FinishReason: "stop",
		}},
		Usage: models.Usage{
			PromptTokens:     promptTok,
			CompletionTokens: compTok,
			TotalTokens:      promptTok + compTok,
		},
	}, nil
}

func (m *MockProvider) Stream(ctx context.Context, req models.ChatCompletionRequest, onToken func(chunk string) error) (models.Usage, error) {
	if m.failErr != nil {
		return models.Usage{}, m.failErr
	}
	reply := generateMockReply(m.name, req)
	words := strings.Fields(reply)
	for i, w := range words {
		if err := sleepCtx(ctx, m.chunkDelay); err != nil {
			return models.Usage{}, err
		}
		tok := w
		if i > 0 {
			tok = " " + w
		}
		if err := onToken(tok); err != nil {
			return models.Usage{}, err
		}
	}
	promptTok := countPromptTokens(req.Messages)
	compTok := EstimateTokens(reply)
	return models.Usage{
		PromptTokens:     promptTok,
		CompletionTokens: compTok,
		TotalTokens:      promptTok + compTok,
	}, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func countPromptTokens(msgs []models.ChatMessage) int {
	total := 0
	for _, m := range msgs {
		total += EstimateTokens(m.Content) + 4
	}
	return total
}

func generateMockReply(providerName string, req models.ChatCompletionRequest) string {
	last := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			last = strings.ToLower(req.Messages[i].Content)
			break
		}
	}
	switch {
	case strings.Contains(last, "json"):
		return `{"status":"ok","provider":"` + providerName + `","model":"` + req.Model + `","summary":"Structured JSON response validated by gateway eval suite."}`
	case strings.Contains(last, "raft"):
		return "Raft is a consensus algorithm that elects a single leader per term, replicates log entries to a majority quorum before committing, and preserves safety across crashes and network partitions."
	case strings.Contains(last, "outbox"):
		return "The transactional outbox pattern writes domain state and outbound events in a single database transaction, then a background relay publishes with confirms for at-least-once delivery."
	case strings.Contains(last, "redis") || strings.Contains(last, "cache"):
		return "Semantic caching hashes exact prompts for instant hits and falls back to embedding cosine similarity to serve paraphrased queries while cutting LLM latency and token cost."
	case strings.Contains(last, "kubernetes") || strings.Contains(last, "hpa"):
		return "Kubernetes Horizontal Pod Autoscaler (HPA) adjusts replica counts dynamically against target CPU or custom utilization metrics while applying stabilization windows to prevent thrashing."
	default:
		return fmt.Sprintf("Processed by %s (%s): your request passed rate-limiting, semantic cache lookup, and tracing guardrails.", providerName, req.Model)
	}
}
