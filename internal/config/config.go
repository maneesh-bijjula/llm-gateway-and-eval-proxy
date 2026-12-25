package config

import (
	"os"
	"strconv"
	"strings"
)

// Config holds runtime settings for the LLM gateway.
type Config struct {
	Port                 string
	DataDir              string
	OpenAIAPIKey         string
	OpenAIBaseURL        string
	FallbackAPIKey       string
	FallbackBaseURL      string
	CacheEnabled         bool
	CacheTTLSeconds      int
	CacheThreshold       float64
	CacheMaxEntries      int
	DefaultRPMLimit      int
	DefaultDailyBudget   float64
	SimulatePrimaryFlaky bool
	AdminAPIKey          string
	AllowedOrigins       []string
}

// Load reads configuration from environment variables with safe local defaults.
func Load() Config {
	port := getEnv("GATEWAY_PORT", "")
	if port == "" {
		port = getEnv("PORT", "8088")
	}
	return Config{
		Port:                 port,
		DataDir:              getEnv("GATEWAY_DATA_DIR", "./data"),
		OpenAIAPIKey:         strings.TrimSpace(os.Getenv("OPENAI_API_KEY")),
		OpenAIBaseURL:        strings.TrimRight(getEnv("OPENAI_BASE_URL", "https://api.openai.com/v1"), "/"),
		FallbackAPIKey:       strings.TrimSpace(os.Getenv("FALLBACK_API_KEY")),
		FallbackBaseURL:      strings.TrimRight(strings.TrimSpace(os.Getenv("FALLBACK_BASE_URL")), "/"),
		CacheEnabled:         getBool("CACHE_ENABLED", true),
		CacheTTLSeconds:      getInt("CACHE_TTL_SECONDS", 300),
		CacheThreshold:       getFloat("CACHE_SIMILARITY_THRESHOLD", 0.72),
		CacheMaxEntries:      getInt("CACHE_MAX_ENTRIES", 500),
		DefaultRPMLimit:      getInt("DEFAULT_RPM_LIMIT", 60),
		DefaultDailyBudget:   getFloat("DEFAULT_DAILY_USD_BUDGET", 2.50),
		SimulatePrimaryFlaky: getBool("SIMULATE_PRIMARY_FLAKY", false),
		AdminAPIKey:          strings.TrimSpace(os.Getenv("GATEWAY_ADMIN_KEY")),
		AllowedOrigins:       splitCSV(os.Getenv("GATEWAY_ALLOWED_ORIGINS")),
	}
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func getFloat(key string, fallback float64) float64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return n
}

func getBool(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return fallback
	}
	return v == "1" || v == "true" || v == "yes"
}
