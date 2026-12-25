package cache

import (
	"fmt"
	"testing"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

func seedCache(n int) (*SemanticCache, CacheScope, []models.ChatMessage, []models.ChatMessage) {
	c := New(true, 5*time.Minute, 0.72, n+10)
	resp := models.ChatCompletionResponse{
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
	targetScope := CacheScope{Tenant: "tenant-bench", Model: "gpt-4o-mini"}
	exactMsgs := []models.ChatMessage{{Role: "user", Content: "Explain Raft consensus algorithm"}}
	paraphrasedMsgs := []models.ChatMessage{{Role: "user", Content: "Please explain the Raft consensus algorithm?"}}

	c.Store(targetScope, exactMsgs, resp, 0.0001)
	for i := 0; i < n-1; i++ {
		sc := CacheScope{Tenant: "tenant-bench", Model: "gpt-4o-mini"}
		// Spread synthetic entries so semantic scan exercises realistic cache cardinality.
		msg := []models.ChatMessage{{Role: "user", Content: fmt.Sprintf("Explain distributed topic number %d with shard replica %d and latency budget %d", i, i%17, i*3)}}
		c.Store(sc, msg, resp, 0.0001)
	}
	return c, targetScope, exactMsgs, paraphrasedMsgs
}

func BenchmarkExactLookup(b *testing.B) {
	for _, size := range []int{10, 100, 500} {
		b.Run(fmt.Sprintf("entries=%d", size), func(b *testing.B) {
			c, scope, exactMsgs, _ := seedCache(size)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				res := c.Lookup(scope, exactMsgs)
				if !res.Hit || res.Status != "HIT_EXACT" {
					b.Fatalf("expected exact hit, got %+v", res)
				}
			}
		})
	}
}

func BenchmarkSemanticLookup(b *testing.B) {
	for _, size := range []int{10, 100, 500} {
		b.Run(fmt.Sprintf("entries=%d", size), func(b *testing.B) {
			c, scope, _, paraphrasedMsgs := seedCache(size)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				res := c.Lookup(scope, paraphrasedMsgs)
				if !res.Hit || res.Status != "HIT_SEMANTIC" {
					b.Fatalf("expected semantic hit, got %+v", res)
				}
			}
		})
	}
}

func BenchmarkSemanticLookupMiss(b *testing.B) {
	for _, size := range []int{100, 500} {
		b.Run(fmt.Sprintf("entries=%d", size), func(b *testing.B) {
			c, scope, _, _ := seedCache(size)
			missMsgs := []models.ChatMessage{{Role: "user", Content: "Completely unrelated astrophysics question about neutron stars"}}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				res := c.Lookup(scope, missMsgs)
				if res.Hit {
					b.Fatalf("expected miss, got %+v", res)
				}
			}
		})
	}
}
