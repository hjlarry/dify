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
	identityrepo "github.com/langgenius/dify/go-api/internal/identity/repo"
	identityhttp "github.com/langgenius/dify/go-api/internal/identity/transport"
	identity "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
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
	accounts := identityrepo.New(storage.PG, cfg.StoragePath)
	console := identityhttp.Console{Auth: &identity.Console{
		Config: cfg, Accounts: accounts, Sessions: identityrepo.NewSessions(storage.Redis, cfg.RedisPrefix),
		SaaS: saas, Enterprise: enterprise,
	}}
	console.Register(mux)
	apps := &app.Service{Auth: console.Auth, Remote: adapter.NewRemote(), Apps: &apprepo.Store{Pool: storage.PG, Cache: storage.Redis, Prefix: cfg.RedisPrefix, StoragePath: cfg.StoragePath}}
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
