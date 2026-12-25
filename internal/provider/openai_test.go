package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenAIPayloadStripsGatewayFields(t *testing.T) {
	var seen map[string]any
	p := NewOpenAIProvider("test", "https://example.invalid/v1", "k")
	p.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			body := `{"id":"1","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(body)),
			}, nil
		}),
	}

	temp := 0.2
	_, err := p.Complete(context.Background(), models.ChatCompletionRequest{
		Model:         "gpt-4o-mini",
		Messages:      []models.ChatMessage{{Role: "user", Content: "hi"}},
		Temperature:   &temp,
		MaxTokens:     128,
		CacheBypass:   true,
		SimulateFault: "primary_500",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, leaked := seen["x_simulate_fault"]; leaked {
		t.Fatalf("x_simulate_fault leaked to upstream provider")
	}
	if _, leaked := seen["x_cache_bypass"]; leaked {
		t.Fatalf("x_cache_bypass leaked to upstream provider")
	}
	if seen["model"] != "gpt-4o-mini" {
		t.Fatalf("expected model gpt-4o-mini, got %v", seen["model"])
	}
}
