package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/adapter"
	apprepo "github.com/langgenius/dify/go-api/internal/app/repo"
	apphttp "github.com/langgenius/dify/go-api/internal/app/transport"
	app "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/document"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg := config.LoadFromEnv()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	saas, enterprise, err := httpclient.New(cfg)
	if err != nil {
		logger.Error("invalid commercial configuration", "err", err)
		os.Exit(1)
	}
	storage, err := db.Open(ctx, cfg)
	if err != nil {
		logger.Error("cannot initialize storage", "err", err)
		os.Exit(1)
	}
	defer storage.Close()
	mux := httpserver.NewMux()
	console, _ := identity.Register(mux, cfg, storage, saas, enterprise)
	providers, daemon, err := provider.Register(mux, storage, console.Auth, console.Required)
	if err != nil {
		logger.Error("invalid plugin daemon configuration", "err", err)
		os.Exit(1)
	}
	defer daemon.Close()
	apps := &app.Service{Auth: console.Auth, Plugins: providers, Remote: adapter.NewRemote(), Apps: &apprepo.Store{Pool: storage.PG, Cache: storage.Redis, Prefix: cfg.RedisPrefix, StoragePath: cfg.StoragePath}}
	objects, err := blob.Open(ctx, cfg.StoragePath)
	if err != nil {
		logger.Error("cannot initialize object storage", "err", err)
		os.Exit(1)
	}
	extractor, err := document.NewExtractor(os.Getenv("UNSTRUCTURED_API_URL"), os.Getenv("UNSTRUCTURED_API_KEY"), 0)
	if err != nil {
		logger.Error("invalid unstructured service configuration", "err", err)
		os.Exit(1)
	}
	datasets := knowledge.Register(mux, storage, console.Auth, console.Required, knowledge.Dependencies{RankClient: daemon, SourcePlugins: daemon, Generator: daemon, Online: daemon, Vault: providers.Vault, TokenCounter: daemon, Embedding: daemon, Models: providers, Tags: apps.Apps, Objects: objects, Extractor: extractor})
	defer datasets.Close()
	apphttp.API{Service: apps, Required: console.Required}.Register(mux)
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("go-api starting", "addr", cfg.HTTPAddr, "edition", cfg.Edition)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("go-api server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("go-api graceful shutdown failed", "err", err)
		os.Exit(1)
	}
	logger.Info("go-api stopped cleanly")
}
