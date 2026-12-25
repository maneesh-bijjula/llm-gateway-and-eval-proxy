package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

// OpenAIProvider proxies requests to any OpenAI-compatible HTTP endpoint (OpenAI, Ollama, vLLM, Groq, etc.).
type OpenAIProvider struct {
	name    string
	baseURL string
	apiKey  string
	client  *http.Client
}

// NewOpenAIProvider constructs an OpenAI-compatible upstream provider.
func NewOpenAIProvider(name, baseURL, apiKey string) *OpenAIProvider {
	return &OpenAIProvider{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		client: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

func (p *OpenAIProvider) Name() string { return p.name }

// upstreamChatRequest strips gateway-only control fields (x_cache_bypass, x_simulate_fault)
// before forwarding payloads to OpenAI-compatible upstream providers.
type upstreamChatRequest struct {
	Model       string               `json:"model"`
	Messages    []models.ChatMessage `json:"messages"`
	Stream      bool                 `json:"stream,omitempty"`
	Temperature *float64             `json:"temperature,omitempty"`
	MaxTokens   int                  `json:"max_tokens,omitempty"`
}

func toUpstreamRequest(req models.ChatCompletionRequest, stream bool) upstreamChatRequest {
	return upstreamChatRequest{
		Model:       req.Model,
		Messages:    req.Messages,
		Stream:      stream,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
	}
}

func (p *OpenAIProvider) Complete(ctx context.Context, req models.ChatCompletionRequest) (models.ChatCompletionResponse, error) {
	body, err := json.Marshal(toUpstreamRequest(req, false))
	if err != nil {
		return models.ChatCompletionResponse{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return models.ChatCompletionResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return models.ChatCompletionResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return models.ChatCompletionResponse{}, fmt.Errorf("upstream %s returned %d: %s", p.name, resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	var out models.ChatCompletionResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return models.ChatCompletionResponse{}, err
	}
	return out, nil
}

func (p *OpenAIProvider) Stream(ctx context.Context, req models.ChatCompletionRequest, onToken func(chunk string) error) (models.Usage, error) {
	body, err := json.Marshal(toUpstreamRequest(req, true))
	if err != nil {
		return models.Usage{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return models.Usage{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return models.Usage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return models.Usage{}, fmt.Errorf("upstream %s returned %d: %s", p.name, resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	var collected strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			delta := chunk.Choices[0].Delta.Content
			collected.WriteString(delta)
			if err := onToken(delta); err != nil {
				return models.Usage{}, err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return models.Usage{}, err
	}
	promptTok := countPromptTokens(req.Messages)
	compTok := EstimateTokens(collected.String())
	return models.Usage{
		PromptTokens:     promptTok,
		CompletionTokens: compTok,
		TotalTokens:      promptTok + compTok,
	}, nil
}
