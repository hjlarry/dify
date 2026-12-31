// Package provider composes tenant-scoped credential storage and the plugin
// daemon clients used by Studio and the execution host.
package provider

import (
	"errors"
	"net/http"
	"time"

	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
	"github.com/langgenius/dify/go-api/internal/provider/transport"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func Register(mux *http.ServeMux, storage *db.Connections, auth *accounts.Console, required func(http.HandlerFunc) http.HandlerFunc) (*usecase.Service, *adapter.Client, error) {
	cfg := auth.Config
	if cfg.PluginRemoteHost != "" && (cfg.PluginRemotePort < 1 || cfg.PluginRemotePort > 65535) {
		return nil, nil, errors.New("PLUGIN_REMOTE_INSTALL_PORT must be a port number between 1 and 65535")
	}
	client, err := adapter.New(cfg.PluginDaemonURL, cfg.PluginDaemonKey, cfg.PluginDaemonTimeout)
	if err != nil {
		return nil, nil, err
	}
	store := &repo.Store{Pool: storage.PG, Cache: storage.Redis, Prefix: cfg.RedisPrefix, Secret: cfg.SecretKey}
	svc := &usecase.Service{
		Auth: auth, Daemon: client,
		MCPOAuth:       adapter.NewMCPOAuth(),
		FetchAPISchema: adapter.FetchAPISchema,
		Packages:       adapter.Packages{HTTP: outbound.NewClient(120 * time.Second), MarketplaceURL: cfg.MarketplaceAPIURL},
		Store:          store,
		Vault:          repo.Vault{Pool: storage.PG, Keys: crypto.CredentialKeys{Root: cfg.StoragePath, Objects: storage.Objects, Cache: storage.Redis, Prefix: cfg.RedisPrefix}},
	}
	if cfg.BillingEnabled {
		svc.Hosting = hosting()
		client.Meter = usecase.Meter{SaaS: auth.SaaS, Store: store}
	}
	if mux != nil {
		svc.Hosting.Catalog = trialCatalog()
		transport.API{Service: svc, Required: required}.Register(mux)
	}
	return svc, client, nil
}
