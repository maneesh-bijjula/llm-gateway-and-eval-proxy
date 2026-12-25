package cache

import (
	"testing"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

func TestLRUEvictionAndTTLExpiryCleanIndexes(t *testing.T) {
	c := New(true, 40*time.Millisecond, 0.72, 2)
	scope := CacheScope{Tenant: "t1", Model: "gpt-4o-mini"}
	resp := models.ChatCompletionResponse{
		ID:      "r",
		Choices: []models.Choice{{Message: models.ChatMessage{Role: "assistant", Content: "ok"}}},
	}

	m1 := []models.ChatMessage{{Role: "user", Content: "alpha bravo charlie"}}
	m2 := []models.ChatMessage{{Role: "user", Content: "delta echo foxtrot"}}
	m3 := []models.ChatMessage{{Role: "user", Content: "golf hotel india"}}

	c.Store(scope, m1, resp, 0.001)
	time.Sleep(5 * time.Millisecond)
	c.Store(scope, m2, resp, 0.001)
	// Touch m1 so m2 becomes the LRU victim.
	if hit := c.Lookup(scope, m1); !hit.Hit {
		t.Fatal("expected m1 hit before eviction")
	}
	c.Store(scope, m3, resp, 0.001)

	if c.Len() != 2 {
		t.Fatalf("expected len 2 after LRU eviction, got %d", c.Len())
	}
	if hit := c.Lookup(scope, m2); hit.Hit {
		t.Fatal("expected m2 to be evicted by LRU")
	}
	if hit := c.Lookup(scope, m1); !hit.Hit {
		t.Fatal("expected touched m1 to remain cached")
	}

	// Wait past TTL and verify lookup and postings cleanup.
	time.Sleep(50 * time.Millisecond)
	if hit := c.Lookup(scope, m1); hit.Hit {
		t.Fatal("expected m1 to expire after TTL")
	}
	if got := c.Len(); got != 0 {
		t.Fatalf("expected 0 entries after TTL sweep, got %d", got)
	}
	if len(c.buckets) != 0 {
		t.Fatalf("expected empty buckets map after TTL sweep, got %d", len(c.buckets))
	}
}
