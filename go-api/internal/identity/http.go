// Package identity wires the console and service middleware against the same
// workspace, cookie, token and commercial configuration.
package identity

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/adapter"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

func Register(mux *http.ServeMux, cfg config.Config, store *db.Connections, saas commercial.SaaSPort, enterprise commercial.EnterprisePort) (transport.Console, transport.ServiceAuth) {
	accounts := repo.New(store.PG, cfg.StoragePath)
	accounts.Keys = store.CredentialKeys(cfg)
	if cfg.Marketplace {
		accounts.DefaultPluginIDs = cfg.DefaultPluginIDs
	}
	console := transport.Console{Auth: &usecase.Console{
		ReportInstance:      adapter.NewInstanceReporter(cfg.CommunityTelemetry),
		Social:              adapter.NewSocial(cfg.Console),
		FetchClientMetadata: adapter.NewMCPMetadataFetcher(),
		LookupRelease:       adapter.NewReleaseLookup(cfg.CheckUpdateURL),
		Config:              cfg, Accounts: accounts, Sessions: repo.NewSessions(store.Redis, cfg.RedisPrefix),
		SaaS: saas, Enterprise: enterprise,
	}}
	if cfg.EngineRouteKey != "" {
		console.Auth.Engines = repo.NewEngineStore(store.PG, store.Redis, cfg.RedisPrefix)
	}
	if cfg.Edition == "CLOUD" {
		console.Auth.Human = adapter.NewTurnstile(cfg.TurnstileSecret, cfg.TurnstileHosts)
	}
	service := transport.ServiceAuth{Store: accounts}
	if mux != nil {
		console.Register(mux)
		service.Register(mux)
	}
	return console, service
}
