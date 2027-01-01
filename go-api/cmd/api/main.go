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

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	apphttp "github.com/langgenius/dify/go-api/internal/app/transport"
	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	chathttp "github.com/langgenius/dify/go-api/internal/conversation/transport"
	identityhttp "github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	knowledgehttp "github.com/langgenius/dify/go-api/internal/knowledge/transport"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver/apidocs"
	providerhttp "github.com/langgenius/dify/go-api/internal/provider/transport"
	skillhttp "github.com/langgenius/dify/go-api/internal/skill/transport"
	triggerstore "github.com/langgenius/dify/go-api/internal/trigger/repo"
	triggerhttp "github.com/langgenius/dify/go-api/internal/trigger/transport"
	triggers "github.com/langgenius/dify/go-api/internal/trigger/usecase"
	workflowhttp "github.com/langgenius/dify/go-api/internal/workflow/transport"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	cfg, err := config.DeploymentFromEnv()
	if err != nil {
		logger.Error("invalid API configuration", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	mux := httpserver.NewMux()
	b, err := backend.Open(ctx, cfg, mux)
	if err != nil {
		logger.Error("cannot initialize API dependencies", "err", err)
		os.Exit(1)
	}
	defer b.Close()
	mux.HandleFunc("GET /threads", b.Console.Admin(httpserver.Threads))
	mux.HandleFunc("GET /db-pool-stat", b.Console.Admin(httpserver.PoolStats(b.Storage.PG)))
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		check, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if b.Storage.Ping(check) != nil {
			httpserver.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		httpserver.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	launcher := usecase.NewLauncher(b.Workflows.Worker(), b.Workflows.Parallelism)
	defer launcher.Close(cfg.ShutdownTimeout)
	studio := apphttp.API{Service: b.Apps, Files: b.Knowledge.Files, Required: b.Console.Required, MCP: apps.MCP{Users: b.Tokens.Store, Chats: b.Chats, Launcher: launcher}}
	studio.Register(mux)
	studio.RegisterEnterprise(mux, b.Console.Inner, b.Knowledge.Store)
	skills := skillhttp.API{Models: b.Providers, Client: b.Daemon, Transfers: b.Knowledge.Transfers, Store: b.Skills, Auth: b.Console.Auth, Required: b.Console.Required, Uploads: b.Knowledge.Files.Limits}
	skills.Register(mux)
	studio.RegisterService(mux, b.Tokens)
	knowledge.RegisterAppFiles(mux, b.Knowledge.Files, b.Tokens, b.Console.WebRequired, b.Workflows)
	apphttp.Share{Service: b.Apps, Auth: b.Console, Files: b.Knowledge.Files}.Register(mux)
	debugEvents := triggerstore.DebugEvents{Redis: b.Storage.Redis, Prefix: cfg.RedisPrefix}
	events := triggerstore.Store{Pool: b.Storage.PG}
	plugins := triggers.Plugins{Store: events, Drafts: b.Providers.Store, Client: b.Daemon, Vault: b.Providers.Vault, TriggerURL: cfg.TriggerURL, Debug: debugEvents}
	workflowhttp.API{WebRequired: b.Console.WebRequired, Triggers: triggers.Debugger{Store: debugEvents, Plugins: plugins}, Apps: b.Apps, Service: b.Workflows, Tokens: b.Tokens, Launcher: launcher, Required: b.Console.Required}.Register(mux)
	innerKey := cfg.PluginInnerKey
	if cfg.PluginDaemonKey == "" {
		innerKey = ""
	}
	skills.RegisterInner(mux, innerKey)
	knowledgehttp.API{Service: b.Knowledge}.RegisterDefaultCredential(mux, innerKey)
	studio.RegisterTraceBatches(mux, innerKey, cfg.Tracing)
	chats := chathttp.API{WebRequired: b.Console.WebRequired, Service: b.Chats, PluginUsers: b.Tokens.Store, InnerKey: innerKey, Apps: b.Apps, Tokens: b.Tokens, Launcher: launcher, Required: b.Console.Required}
	chats.Register(mux)
	triggerhttp.API{
		Plugins:    plugins,
		Webhooks:   triggers.Webhooks{Debug: debugEvents, Store: events, Users: b.Tokens.Store, Files: b.Knowledge.Files, Dispatcher: triggers.Dispatcher{Store: events, Workflows: b.Workflows}},
		TriggerURL: cfg.TriggerURL, WebhookBodyLimit: cfg.WebhookBodyLimit,
	}.Register(mux)
	open := identityhttp.NewOpenAPI(b.Console)
	studio.RegisterOpenAPI(open.Handle)
	skills.RegisterOpenAPI(open.Handle)
	providerAdmin := providerhttp.API{Service: b.Providers}
	providerAdmin.RegisterOpenAPI(open.Handle)
	providerAdmin.RegisterEnterprise(mux, b.Console.Inner)
	chats.RegisterOpenAPI(open.Handle)
	kb := knowledgehttp.API{Service: b.Knowledge, Required: b.Console.Required}
	kb.RegisterSpaces(mux, cfg.AgentShellEnabled)
	kb.RegisterOpenAPI(mux, open.Handle)
	kb.RegisterGrantMint(mux, b.Console.Inner)
	b.Console.RegisterKnowledgeMCP(mux, kb.ServeMCP)
	open.Register(mux)
	apidocs.Register(mux, cfg.SwaggerEnabled, cfg.SwaggerPath, !cfg.DisableOpenAPI, b.Console.Auth.Engines != nil)
	handler := httpserver.ForwardedHeaders(httpserver.BrowserAccess(mux, cfg.Console, b.Console.EnterpriseLicense), cfg.TrustForwarded)
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           b.Telemetry.HTTP(open.Stamp(handler)),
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
