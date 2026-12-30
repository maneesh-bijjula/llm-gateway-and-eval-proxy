package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

// Store keeps traces, golden eval cases, and eval runs in memory with optional JSON disk persistence.
type Store struct {
	mu       sync.RWMutex
	dataDir  string
	traces   []models.Trace
	evals    []models.EvalCase
	evalRuns []models.EvalRun

	totalRequests int64
	cacheHits     int64
	failovers     int64
	rateLimited   int64
	totalSpendUSD float64
	totalSavedUSD float64
	totalTTFTMs   int64
	totalLatMs    int64
	totalTokens   int64
	latCount      int64
}

// New initializes a Store and seeds 2 realistic starter eval cases if none exist.
func New(dataDir string) *Store {
	s := &Store{dataDir: dataDir}
	if dataDir != "" {
		_ = os.MkdirAll(dataDir, 0o755)
		s.loadDisk()
	}
	if len(s.evals) == 0 {
		s.evals = []models.EvalCase{
			{
				ID:               "eval-raft-summary",
				Name:             "Raft Consensus Accuracy",
				Messages:         []models.ChatMessage{{Role: "user", Content: "Explain Raft consensus algorithm briefly"}},
				MustContain:      []string{"leader", "majority", "term"},
				MaxLatencyMs:     1500,
				BaselineModel:    "gpt-4o",
				BaselineCostUSD:  0.0005,
				BaselineLatencyMs: 320,
				CreatedAt:        time.Now().UTC(),
			},
			{
				ID:               "eval-json-output",
				Name:             "Structured JSON Contract",
				Messages:         []models.ChatMessage{{Role: "user", Content: "Return a valid JSON status summary"}},
				MustContain:      []string{"status", "ok"},
				RequireValidJSON: true,
				MaxLatencyMs:     1500,
				BaselineModel:    "gpt-4o",
				BaselineCostUSD:  0.0004,
				BaselineLatencyMs: 280,
				CreatedAt:        time.Now().UTC(),
			},
		}
	}
	return s
}

func (s *Store) loadDisk() {
	if b, err := os.ReadFile(filepath.Join(s.dataDir, "evals.json")); err == nil {
		_ = json.Unmarshal(b, &s.evals)
	}
	if b, err := os.ReadFile(filepath.Join(s.dataDir, "runs.json")); err == nil {
		_ = json.Unmarshal(b, &s.evalRuns)
	}
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *Store) saveEvalsLocked() {
	if s.dataDir == "" {
		return
	}
	if b, err := json.MarshalIndent(s.evals, "", "  "); err == nil {
		_ = writeFileAtomic(filepath.Join(s.dataDir, "evals.json"), b)
	}
}

func (s *Store) saveRunsLocked() {
	if s.dataDir == "" {
		return
	}
	if b, err := json.MarshalIndent(s.evalRuns, "", "  "); err == nil {
		_ = writeFileAtomic(filepath.Join(s.dataDir, "runs.json"), b)
	}
}

// AddTrace stores a completed trace and updates aggregate telemetry.
func (s *Store) AddTrace(t models.Trace) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.totalRequests++
	if t.CacheStatus == "HIT_EXACT" || t.CacheStatus == "HIT_SEMANTIC" {
		s.cacheHits++
		s.totalSavedUSD += t.SavedCostUSD
	}
	if t.FailoverCount > 0 {
		s.failovers += int64(t.FailoverCount)
	}
	if t.StatusCode == 429 {
		s.rateLimited++
	}
	s.totalSpendUSD += t.CostUSD
	s.totalTokens += int64(t.Usage.TotalTokens)
	if t.StatusCode < 400 {
		s.latCount++
		s.totalLatMs += t.TotalLatencyMs
		s.totalTTFTMs += t.TTFTMs
	}
	s.traces = append([]models.Trace{t}, s.traces...)
	if len(s.traces) > 100 {
		s.traces = s.traces[:100]
	}
}

// ListTraces returns newest-first traces.
func (s *Store) ListTraces(limit int) []models.Trace {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.traces) {
		limit = len(s.traces)
	}
	out := make([]models.Trace, limit)
	copy(out, s.traces[:limit])
	return out
}

// GetTrace returns a single trace by ID.
func (s *Store) GetTrace(id string) (models.Trace, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range s.traces {
		if t.ID == id {
			return t, true
		}
	}
	return models.Trace{}, false
}

// AddEvalCase saves a golden eval case.
func (s *Store) AddEvalCase(c models.EvalCase) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evals = append([]models.EvalCase{c}, s.evals...)
	s.saveEvalsLocked()
}

// ListEvalCases returns saved eval cases.
func (s *Store) ListEvalCases() []models.EvalCase {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.EvalCase, len(s.evals))
	copy(out, s.evals)
	return out
}

// AddEvalRun saves a replay run.
func (s *Store) AddEvalRun(r models.EvalRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evalRuns = append([]models.EvalRun{r}, s.evalRuns...)
	if len(s.evalRuns) > 25 {
		s.evalRuns = s.evalRuns[:25]
	}
	s.saveRunsLocked()
}

// ListEvalRuns returns recent eval runs.
func (s *Store) ListEvalRuns() []models.EvalRun {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.EvalRun, len(s.evalRuns))
	copy(out, s.evalRuns)
	return out
}

// Stats returns live gateway telemetry.
func (s *Store) Stats(cacheEntries int, providers []string) models.Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var hitRate float64
	if s.totalRequests > 0 {
		hitRate = float64(s.cacheHits) / float64(s.totalRequests)
	}
	var avgTTFT, avgLat int64
	if s.latCount > 0 {
		avgTTFT = s.totalTTFTMs / s.latCount
		avgLat = s.totalLatMs / s.latCount
	}
	return models.Stats{
		TotalRequests:   s.totalRequests,
		CacheHits:       s.cacheHits,
		CacheHitRate:    hitRate,
		CacheEntries:    cacheEntries,
		Failovers:       s.failovers,
		RateLimited:     s.rateLimited,
		TotalSpendUSD:   s.totalSpendUSD,
		TotalSavedUSD:   s.totalSavedUSD,
		AvgTTFTMs:       avgTTFT,
		AvgLatencyMs:    avgLat,
		TotalTokens:     s.totalTokens,
		ActiveProviders: providers,
	}
}
