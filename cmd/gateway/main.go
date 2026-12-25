package main

import (
	"context"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/cache"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/config"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/limiter"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/provider"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/server"
	"github.com/maneesh-bijjula/llm-gateway-and-eval-proxy/internal/store"
)

func main() {
	cfg := config.Load()

	var chain []provider.Provider
	if cfg.OpenAIAPIKey != "" {
		chain = append(chain, provider.NewOpenAIProvider("openai", cfg.OpenAIBaseURL, cfg.OpenAIAPIKey))
	}
	if cfg.FallbackBaseURL != "" {
		chain = append(chain, provider.NewOpenAIProvider("fallback-upstream", cfg.FallbackBaseURL, cfg.FallbackAPIKey))
	}
	// Always keep built-in deterministic mocks available when real keys aren't configured (or as last-resort demo fallback).
	if len(chain) == 0 {
		chain = []provider.Provider{
			provider.NewMockProvider("mock-primary", 25*time.Millisecond),
			provider.NewMockProvider("mock-fallback", 12*time.Millisecond),
		}
	}

	router := provider.NewRouter(chain)
	semCache := cache.New(
		cfg.CacheEnabled,
		time.Duration(cfg.CacheTTLSeconds)*time.Second,
		cfg.CacheThreshold,
		cfg.CacheMaxEntries,
	)
	lim := limiter.New(cfg.DefaultRPMLimit, cfg.DefaultDailyBudget)
	st := store.New(cfg.DataDir)

	var webFS fs.FS
	if stat, err := os.Stat("web/dist"); err == nil && stat.IsDir() {
		webFS = os.DirFS("web/dist")
	}

	srv := server.New(router, semCache, lim, st, webFS)
	srv.SetAuth(cfg.AdminAPIKey, cfg.AllowedOrigins)
	if cfg.AdminAPIKey == "" {
		log.Println("WARNING: GATEWAY_ADMIN_KEY is unset; /api/* and /metrics are open for local demo use. Set GATEWAY_ADMIN_KEY before exposing publicly.")
	}
	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("LLM Gateway listening on http://localhost:%s (providers: %v)", cfg.Port, router.Names())
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	log.Println("LLM Gateway stopped cleanly.")
}
