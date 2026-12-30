package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
)

func TestAtomicPersistenceRoundTripAndCorruptReload(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	ec := models.EvalCase{
		ID:        "eval-persist-1",
		Name:      "Persistence smoke",
		Messages:  []models.ChatMessage{{Role: "user", Content: "ping"}},
		CreatedAt: time.Now().UTC(),
	}
	s.AddEvalCase(ec)
	s.AddEvalRun(models.EvalRun{ID: "run-1", Model: "gpt-4o-mini", TotalCases: 1, PassedCases: 1})

	// Reload from disk.
	s2 := New(dir)
	if len(s2.ListEvalCases()) != 3 {
		t.Fatalf("expected 3 eval cases after reload, got %d", len(s2.ListEvalCases()))
	}
	if len(s2.ListEvalRuns()) != 1 {
		t.Fatalf("expected 1 eval run after reload, got %d", len(s2.ListEvalRuns()))
	}

	// Ensure no stray temp files remained.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			t.Fatalf("unexpected non-json temp file left behind: %s", e.Name())
		}
	}

	// Corrupt evals.json and verify graceful fallback to seeded defaults.
	if err := os.WriteFile(filepath.Join(dir, "evals.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	s3 := New(dir)
	if len(s3.ListEvalCases()) < 2 {
		t.Fatalf("expected fallback seeded eval cases on corrupt file, got %d", len(s3.ListEvalCases()))
	}
}
