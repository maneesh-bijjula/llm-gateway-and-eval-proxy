package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/models"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/provider"
)

// Runner replays golden EvalCases against a candidate model and scores assertions.
type Runner struct {
	router *provider.Router
}

// NewRunner creates an eval Runner backed by the gateway's provider router.
func NewRunner(router *provider.Router) *Runner {
	return &Runner{router: router}
}

// Run executes all provided cases sequentially against candidateModel.
func (r *Runner) Run(ctx context.Context, candidateModel string, cases []models.EvalCase) models.EvalRun {
	if candidateModel == "" {
		candidateModel = "gpt-4o-mini"
	}
	run := models.EvalRun{
		ID:         fmt.Sprintf("run-%d", time.Now().UnixNano()),
		Model:      candidateModel,
		CreatedAt:  time.Now().UTC(),
		TotalCases: len(cases),
		Results:    make([]models.EvalResult, 0, len(cases)),
	}

	var totalLat int64
	for _, tc := range cases {
		start := time.Now()
		resp, provName, _, _, err := r.router.CompleteWithFailover(ctx, models.ChatCompletionRequest{
			Model:    candidateModel,
			Messages: tc.Messages,
		}, 0)
		dur := time.Since(start).Milliseconds()
		res := models.EvalResult{
			CaseID:    tc.ID,
			CaseName:  tc.Name,
			Model:     candidateModel,
			Provider:  provName,
			LatencyMs: dur,
			Passed:    true,
		}
		if err != nil {
			res.Passed = false
			res.Failures = append(res.Failures, "provider error: "+err.Error())
			run.Results = append(run.Results, res)
			continue
		}

		content := ""
		if len(resp.Choices) > 0 {
			content = resp.Choices[0].Message.Content
		}
		res.OutputPreview = truncate(content, 180)
		res.CostUSD = provider.EstimateCostUSD(candidateModel, resp.Usage.PromptTokens, resp.Usage.CompletionTokens)
		res.CostDeltaUSD = res.CostUSD - tc.BaselineCostUSD
		res.LatencyDeltaMs = res.LatencyMs - tc.BaselineLatencyMs

		lower := strings.ToLower(content)
		for _, sub := range tc.MustContain {
			if sub == "" {
				continue
			}
			if strings.Contains(lower, strings.ToLower(sub)) {
				res.Checks = append(res.Checks, fmt.Sprintf("contains %q", sub))
			} else {
				res.Passed = false
				res.Failures = append(res.Failures, fmt.Sprintf("missing expected substring %q", sub))
			}
		}

		if tc.RequireValidJSON {
			var probe any
			if json.Unmarshal([]byte(strings.TrimSpace(content)), &probe) == nil {
				res.Checks = append(res.Checks, "valid JSON schema")
			} else {
				res.Passed = false
				res.Failures = append(res.Failures, "response is not valid JSON")
			}
		}

		if tc.MaxLatencyMs > 0 {
			if dur <= tc.MaxLatencyMs {
				res.Checks = append(res.Checks, fmt.Sprintf("latency %dms <= %dms", dur, tc.MaxLatencyMs))
			} else {
				res.Passed = false
				res.Failures = append(res.Failures, fmt.Sprintf("latency %dms exceeded %dms budget", dur, tc.MaxLatencyMs))
			}
		}

		if res.Passed {
			run.PassedCases++
		}
		run.TotalCostUSD += res.CostUSD
		totalLat += dur
		run.Results = append(run.Results, res)
	}

	if len(cases) > 0 {
		run.AvgLatencyMs = totalLat / int64(len(cases))
	}
	return run
}

func truncate(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
