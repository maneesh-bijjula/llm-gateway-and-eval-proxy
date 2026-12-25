package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

var nonAlphaNum = regexp.MustCompile(`[^a-z0-9\s]+`)

var stopWords = map[string]struct{}{
	"the": {}, "a": {}, "an": {}, "is": {}, "are": {}, "of": {}, "to": {}, "in": {},
	"for": {}, "and": {}, "or": {}, "on": {}, "with": {}, "me": {}, "please": {}, "can": {},
	"you": {}, "could": {}, "would": {}, "about": {}, "this": {}, "that": {}, "it": {},
}

// CacheScope isolates cache entries by tenant, model, and response-shaping parameters.
type CacheScope struct {
	Tenant      string
	Model       string
	Temperature *float64
	MaxTokens   int
}

func (s CacheScope) paramsKey() string {
	temp := "unset"
	if s.Temperature != nil {
		temp = strconv.FormatFloat(*s.Temperature, 'f', -1, 64)
	}
	return fmt.Sprintf("t=%s|m=%d", temp, s.MaxTokens)
}

// Entry stores a cached completion response plus its normalized embedding vector.
type Entry struct {
	Key        string
	Tenant     string
	Model      string
	ParamsKey  string
	ExactHash  string
	Vector     map[string]float64
	Response   models.ChatCompletionResponse
	CostUSD    float64
	CreatedAt  time.Time
	LastAccess time.Time
}

// LookupResult describes a cache hit or miss.
type LookupResult struct {
	Hit        bool
	Status     string // "HIT_EXACT", "HIT_SEMANTIC", "MISS"
	Similarity float64
	Response   models.ChatCompletionResponse
	CostUSD    float64
}

// SemanticCache provides exact SHA-256 lookup plus cosine-similarity semantic matching with TTL and LRU eviction.
type SemanticCache struct {
	mu         sync.RWMutex
	enabled    bool
	ttl        time.Duration
	threshold  float64
	maxEntries int
	entries    []*Entry
	byHash     map[string]*Entry
}

// New constructs a SemanticCache.
func New(enabled bool, ttl time.Duration, threshold float64, maxEntries int) *SemanticCache {
	if maxEntries <= 0 {
		maxEntries = 500
	}
	if threshold <= 0 || threshold > 1 {
		threshold = 0.72
	}
	return &SemanticCache{
		enabled:    enabled,
		ttl:        ttl,
		threshold:  threshold,
		maxEntries: maxEntries,
		byHash:     make(map[string]*Entry),
	}
}

// Lookup searches for an exact hash match first, then falls back to cosine similarity within the same tenant, model, and options.
func (c *SemanticCache) Lookup(scope CacheScope, messages []models.ChatMessage) LookupResult {
	if !c.enabled {
		return LookupResult{Hit: false, Status: "BYPASS"}
	}

	paramsKey := scope.paramsKey()
	promptText := flattenPrompt(messages)
	exact := hashKey(scope.Tenant, scope.Model, paramsKey, promptText)
	vec := embedText(promptText)
	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictExpiredLocked(now)

	if e, ok := c.byHash[exact]; ok {
		e.LastAccess = now
		return LookupResult{
			Hit:        true,
			Status:     "HIT_EXACT",
			Similarity: 1.0,
			Response:   e.Response,
			CostUSD:    e.CostUSD,
		}
	}

	var best *Entry
	bestSim := 0.0
	for _, e := range c.entries {
		if e.Tenant != scope.Tenant || e.Model != scope.Model || e.ParamsKey != paramsKey {
			continue
		}
		sim := cosineSimilarity(vec, e.Vector)
		if sim >= c.threshold && sim > bestSim {
			bestSim = sim
			best = e
		}
	}
	if best != nil {
		best.LastAccess = now
		return LookupResult{
			Hit:        true,
			Status:     "HIT_SEMANTIC",
			Similarity: bestSim,
			Response:   best.Response,
			CostUSD:    best.CostUSD,
		}
	}
	return LookupResult{Hit: false, Status: "MISS"}
}

// Store adds or refreshes a tenant-scoped cached response.
func (c *SemanticCache) Store(scope CacheScope, messages []models.ChatMessage, resp models.ChatCompletionResponse, costUSD float64) {
	if !c.enabled {
		return
	}
	paramsKey := scope.paramsKey()
	promptText := flattenPrompt(messages)
	exact := hashKey(scope.Tenant, scope.Model, paramsKey, promptText)
	now := time.Now()

	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictExpiredLocked(now)

	if e, ok := c.byHash[exact]; ok {
		e.Response = resp
		e.CostUSD = costUSD
		e.CreatedAt = now
		e.LastAccess = now
		return
	}

	if len(c.entries) >= c.maxEntries {
		c.evictLRULocked()
	}

	entry := &Entry{
		Key:        exact,
		Tenant:     scope.Tenant,
		Model:      scope.Model,
		ParamsKey:  paramsKey,
		ExactHash:  exact,
		Vector:     embedText(promptText),
		Response:   resp,
		CostUSD:    costUSD,
		CreatedAt:  now,
		LastAccess: now,
	}
	c.entries = append(c.entries, entry)
	c.byHash[exact] = entry
}

// Clear drops all cached entries.
func (c *SemanticCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.byHash = make(map[string]*Entry)
}

// Len returns the number of active cached entries.
func (c *SemanticCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictExpiredLocked(time.Now())
	return len(c.entries)
}

func (c *SemanticCache) evictExpiredLocked(now time.Time) {
	if c.ttl <= 0 {
		return
	}
	kept := c.entries[:0]
	for _, e := range c.entries {
		if now.Sub(e.CreatedAt) > c.ttl {
			delete(c.byHash, e.ExactHash)
			continue
		}
		kept = append(kept, e)
	}
	c.entries = kept
}

func (c *SemanticCache) evictLRULocked() {
	if len(c.entries) == 0 {
		return
	}
	oldestIdx := 0
	for i := 1; i < len(c.entries); i++ {
		if c.entries[i].LastAccess.Before(c.entries[oldestIdx].LastAccess) {
			oldestIdx = i
		}
	}
	victim := c.entries[oldestIdx]
	delete(c.byHash, victim.ExactHash)
	c.entries = append(c.entries[:oldestIdx], c.entries[oldestIdx+1:]...)
}

func flattenPrompt(messages []models.ChatMessage) string {
	var b strings.Builder
	for _, m := range messages {
		b.WriteString(m.Role)
		b.WriteString(":")
		b.WriteString(strings.TrimSpace(m.Content))
		b.WriteString("\n")
	}
	return b.String()
}

func hashKey(tenant, model, paramsKey, text string) string {
	sum := sha256.Sum256([]byte(tenant + "\x00" + model + "\x00" + paramsKey + "\x00" + strings.ToLower(strings.TrimSpace(text))))
	return hex.EncodeToString(sum[:])
}

// embedText builds a normalized hybrid word + stem-prefix + char-trigram TF vector.
// Zero external API calls needed for local paraphrased-prompt matching; swap in OpenAI embeddings in production.
func embedText(text string) map[string]float64 {
	cleaned := nonAlphaNum.ReplaceAllString(strings.ToLower(text), " ")
	tokens := strings.Fields(cleaned)
	vec := make(map[string]float64)
	for _, tok := range tokens {
		if tok == "system" || tok == "user" || tok == "assistant" {
			continue
		}
		if _, skip := stopWords[tok]; skip {
			continue
		}
		// Weight whole tokens heavily
		vec["w:"+tok] += 2.0
		// Add lightweight 4-char stem prefix to catch explain/explaining, consensus/consensuses
		if len(tok) >= 4 {
			vec["s:"+tok[:4]] += 1.0
		}
		// Add character trigrams for typo tolerance & morphology
		for i := 0; i <= len(tok)-3; i++ {
			vec["g:"+tok[i:i+3]] += 0.35
		}
	}
	// L2-normalize
	var normSq float64
	for _, v := range vec {
		normSq += v * v
	}
	if normSq > 0 {
		inv := 1.0 / math.Sqrt(normSq)
		for k, v := range vec {
			vec[k] = v * inv
		}
	}
	return vec
}

func cosineSimilarity(a, b map[string]float64) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	var dot float64
	for k, va := range a {
		if vb, ok := b[k]; ok {
			dot += va * vb
		}
	}
	return dot
}
