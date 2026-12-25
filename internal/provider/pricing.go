package provider

import "strings"

type modelPrice struct {
	inputPer1K  float64
	outputPer1K float64
}

var prices = map[string]modelPrice{
	"gpt-4o":        {inputPer1K: 0.0025, outputPer1K: 0.010},
	"gpt-4o-mini":   {inputPer1K: 0.00015, outputPer1K: 0.0006},
	"claude-sonnet": {inputPer1K: 0.003, outputPer1K: 0.015},
	"gemini-flash":  {inputPer1K: 0.0001, outputPer1K: 0.0004},
	"mock-fast":     {inputPer1K: 0.00015, outputPer1K: 0.0006},
	"mock-accurate": {inputPer1K: 0.0025, outputPer1K: 0.010},
}

// EstimateCostUSD calculates request cost from token counts and model pricing.
func EstimateCostUSD(model string, promptTokens, completionTokens int) float64 {
	m := strings.ToLower(strings.TrimSpace(model))
	p, ok := prices[m]
	if !ok {
		switch {
		case strings.Contains(m, "mini") || strings.Contains(m, "flash"):
			p = modelPrice{inputPer1K: 0.00015, outputPer1K: 0.0006}
		case strings.Contains(m, "claude"):
			p = modelPrice{inputPer1K: 0.003, outputPer1K: 0.015}
		default:
			p = modelPrice{inputPer1K: 0.002, outputPer1K: 0.008}
		}
	}
	return (float64(promptTokens)/1000.0)*p.inputPer1K + (float64(completionTokens)/1000.0)*p.outputPer1K
}

// EstimateTokens approximates token count (~4 chars/token) when a provider omits usage.
func EstimateTokens(text string) int {
	n := len(strings.TrimSpace(text))
	if n == 0 {
		return 0
	}
	tok := (n + 3) / 4
	if tok < 1 {
		return 1
	}
	return tok
}
