package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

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

type bucketKey struct {
	tenant    string
	model     string
	paramsKey string
}

type cacheBucket struct {
	entries  []*Entry
	postings map[string][]*Entry
}

// Entry stores a cached completion response plus its normalized embedding vector.
type Entry struct {
	Key            string
	bucket         bucketKey
	ExactHash      string
	Vector         map[string]float64
	Response       models.ChatCompletionResponse
	CostUSD        float64
	CreatedAt      time.Time
	lastAccessNano atomic.Int64
}

// LookupResult describes a cache hit or miss.
type LookupResult struct {
	Hit        bool
	Status     string // "HIT_EXACT", "HIT_SEMANTIC", "MISS"
	Similarity float64
	Response   models.ChatCompletionResponse
	CostUSD    float64
}

// SemanticCache provides exact SHA-256 lookup plus tenant-partitioned, inverted-index
// cosine-similarity semantic matching with TTL and LRU eviction.
//
// Reads (both exact and semantic) execute concurrently under RLock with atomic LRU updates;
// exact hits short-circuit before tokenization/embedding.
type SemanticCache struct {
	mu         sync.RWMutex
	enabled    bool
	ttl        time.Duration
	threshold  float64
	maxEntries int
	entries    []*Entry
	byHash     map[string]*Entry
	buckets    map[bucketKey]*cacheBucket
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
		buckets:    make(map[bucketKey]*cacheBucket),
	}
}

// Lookup checks the exact hash under RLock first (zero embedding cost), then falls back
// to inverted-index candidate scoring inside the caller's tenant/model/options bucket.
func (c *SemanticCache) Lookup(scope CacheScope, messages []models.ChatMessage) LookupResult {
	if !c.enabled {
		return LookupResult{Hit: false, Status: "BYPASS"}
	}

	bk := bucketKey{
		tenant:    scope.Tenant,
		model:     scope.Model,
		paramsKey: scope.paramsKey(),
	}
	exact := hashKeyMessages(bk, messages)
	now := time.Now()
	nowNano := now.UnixNano()

	// Fast path: exact hash hit under RLock with zero embedding work.
	c.mu.RLock()
	if e, ok := c.byHash[exact]; ok && (c.ttl <= 0 || now.Sub(e.CreatedAt) <= c.ttl) {
		e.lastAccessNano.Store(nowNano)
		res := LookupResult{
			Hit:        true,
			Status:     "HIT_EXACT",
			Similarity: 1.0,
			Response:   e.Response,
			CostUSD:    e.CostUSD,
		}
		c.mu.RUnlock()
		return res
	}
	bucket := c.buckets[bk]
	c.mu.RUnlock()

	if bucket == nil {
		return LookupResult{Hit: false, Status: "MISS"}
	}

	// Build query vector outside the lock to minimize critical section time.
	vec := embedMessages(messages)
	if len(vec) == 0 {
		return LookupResult{Hit: false, Status: "MISS"}
	}

	// Score only candidate entries sharing at least one word/stem token inside the same bucket.
	c.mu.RLock()
	bucket = c.buckets[bk]
	if bucket == nil {
		c.mu.RUnlock()
		return LookupResult{Hit: false, Status: "MISS"}
	}

	// Collect unique query word/stem posting lists ordered rarest-first so high-DF boilerplate
	// tokens (e.g. "explain") don't blow up candidate scoring when selective tokens exist.
	type postingHit struct {
		list []*Entry
		len  int
	}
	var hitsBuf [16]postingHit
	hits := hitsBuf[:0]
	for tok := range vec {
		if len(tok) < 2 || (tok[0] != 'w' && tok[0] != 's') {
			continue
		}
		if list := bucket.postings[tok]; len(list) > 0 {
			hits = append(hits, postingHit{list: list, len: len(list)})
		}
	}
	// Insertion sort ascending by posting list length (typically < 16 terms).
	for i := 1; i < len(hits); i++ {
		cur := hits[i]
		j := i - 1
		for j >= 0 && hits[j].len > cur.len {
			hits[j+1] = hits[j]
			j--
		}
		hits[j+1] = cur
	}

	halfBucket := len(bucket.entries) / 2
	seen := make(map[*Entry]struct{}, 8)
	var best *Entry
	bestSim := 0.0
	for idx, ph := range hits {
		// If we already evaluated at least 2 selective tokens, skip boilerplate tokens
		// appearing in >50% of the bucket (they cannot satisfy the threshold alone).
		if idx >= 2 && halfBucket >= 8 && ph.len > halfBucket {
			break
		}
		for _, e := range ph.list {
			if _, dup := seen[e]; dup {
				continue
			}
			seen[e] = struct{}{}
			if c.ttl > 0 && now.Sub(e.CreatedAt) > c.ttl {
				continue
			}
			sim := cosineSimilarity(vec, e.Vector)
			if sim >= c.threshold && sim > bestSim {
				bestSim = sim
				best = e
			}
		}
	}
	if best != nil {
		best.lastAccessNano.Store(nowNano)
		res := LookupResult{
			Hit:        true,
			Status:     "HIT_SEMANTIC",
			Similarity: bestSim,
			Response:   best.Response,
			CostUSD:    best.CostUSD,
		}
		c.mu.RUnlock()
		return res
	}
	c.mu.RUnlock()
	return LookupResult{Hit: false, Status: "MISS"}
}

// Store adds or refreshes a tenant-scoped cached response and updates the inverted index.
func (c *SemanticCache) Store(scope CacheScope, messages []models.ChatMessage, resp models.ChatCompletionResponse, costUSD float64) {
	if !c.enabled {
		return
	}
	bk := bucketKey{
		tenant:    scope.Tenant,
		model:     scope.Model,
		paramsKey: scope.paramsKey(),
	}
	exact := hashKeyMessages(bk, messages)
	vec := embedMessages(messages)
	now := time.Now()
	nowNano := now.UnixNano()

	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictExpiredLocked(now)

	if e, ok := c.byHash[exact]; ok {
		e.Response = resp
		e.CostUSD = costUSD
		e.CreatedAt = now
		e.lastAccessNano.Store(nowNano)
		return
	}

	if len(c.entries) >= c.maxEntries {
		c.evictLRULocked()
	}

	entry := &Entry{
		Key:       exact,
		bucket:    bk,
		ExactHash: exact,
		Vector:    vec,
		Response:  resp,
		CostUSD:   costUSD,
		CreatedAt: now,
	}
	entry.lastAccessNano.Store(nowNano)

	b := c.buckets[bk]
	if b == nil {
		b = &cacheBucket{postings: make(map[string][]*Entry)}
		c.buckets[bk] = b
	}
	b.entries = append(b.entries, entry)
	for tok := range vec {
		if len(tok) >= 2 && (tok[0] == 'w' || tok[0] == 's') {
			b.postings[tok] = append(b.postings[tok], entry)
		}
	}

	c.entries = append(c.entries, entry)
	c.byHash[exact] = entry
}

// Clear drops all cached entries and inverted-index buckets.
func (c *SemanticCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.byHash = make(map[string]*Entry)
	c.buckets = make(map[bucketKey]*cacheBucket)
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
			c.removeFromIndexesLocked(e)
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
	oldestTS := c.entries[0].lastAccessNano.Load()
	for i := 1; i < len(c.entries); i++ {
		if ts := c.entries[i].lastAccessNano.Load(); ts < oldestTS {
			oldestTS = ts
			oldestIdx = i
		}
	}
	victim := c.entries[oldestIdx]
	c.removeFromIndexesLocked(victim)
	// Order doesn't matter for c.entries; swap-remove is O(1).
	last := len(c.entries) - 1
	c.entries[oldestIdx] = c.entries[last]
	c.entries[last] = nil
	c.entries = c.entries[:last]
}

func (c *SemanticCache) removeFromIndexesLocked(e *Entry) {
	delete(c.byHash, e.ExactHash)
	b := c.buckets[e.bucket]
	if b == nil {
		return
	}
	for tok := range e.Vector {
		if len(tok) < 2 || (tok[0] != 'w' && tok[0] != 's') {
			continue
		}
		list := b.postings[tok]
		for i, cur := range list {
			if cur == e {
				last := len(list) - 1
				list[i] = list[last]
				list[last] = nil
				list = list[:last]
				break
			}
		}
		if len(list) == 0 {
			delete(b.postings, tok)
		} else {
			b.postings[tok] = list
		}
	}
	for i, cur := range b.entries {
		if cur == e {
			last := len(b.entries) - 1
			b.entries[i] = b.entries[last]
			b.entries[last] = nil
			b.entries = b.entries[:last]
			break
		}
	}
	if len(b.entries) == 0 {
		delete(c.buckets, e.bucket)
	}
}

func hashKeyMessages(bk bucketKey, messages []models.ChatMessage) string {
	h := sha256.New()
	writeHashPart(h, bk.tenant)
	writeHashPart(h, bk.model)
	writeHashPart(h, bk.paramsKey)
	for _, m := range messages {
		writeLowerTrimmed(h, m.Role)
		_, _ = h.Write([]byte{':'})
		writeLowerTrimmed(h, m.Content)
		_, _ = h.Write([]byte{'\n'})
	}
	var sum [sha256.Size]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}

func writeHashPart(h interface{ Write([]byte) (int, error) }, s string) {
	_, _ = h.Write([]byte(s))
	_, _ = h.Write([]byte{0})
}

func writeLowerTrimmed(h interface{ Write([]byte) (int, error) }, s string) {
	trimmed := strings.TrimSpace(s)
	var buf [64]byte
	n := 0
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf[n] = c
		n++
		if n == len(buf) {
			_, _ = h.Write(buf[:n])
			n = 0
		}
	}
	if n > 0 {
		_, _ = h.Write(buf[:n])
	}
}

// embedMessages builds a normalized hybrid word + stem-prefix + char-trigram TF vector
// using a single-pass ASCII tokenizer (no regex compilation or intermediate string copies).
func embedMessages(messages []models.ChatMessage) map[string]float64 {
	vec := make(map[string]float64, 16)
	var tokBuf [64]byte

	addToken := func(tok string) {
		if tok == "" || tok == "system" || tok == "user" || tok == "assistant" {
			return
		}
		if _, skip := stopWords[tok]; skip {
			return
		}
		vec["w:"+tok] += 2.0
		if len(tok) >= 4 {
			vec["s:"+tok[:4]] += 1.0
		}
		for i := 0; i <= len(tok)-3; i++ {
			vec["g:"+tok[i:i+3]] += 0.35
		}
	}

	for _, m := range messages {
		s := m.Content
		n := 0
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
			if isAlnum {
				if n < len(tokBuf) {
					tokBuf[n] = c
					n++
				}
			} else if n > 0 {
				addToken(string(tokBuf[:n]))
				n = 0
			}
		}
		if n > 0 {
			addToken(string(tokBuf[:n]))
		}
	}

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
