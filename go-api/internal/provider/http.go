// Package provider composes tenant-scoped credential storage and the plugin
// daemon clients used by Studio and the execution host.
package provider

import (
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
	client, err := adapter.New(cfg.PluginDaemonURL, cfg.PluginDaemonKey, cfg.PluginDaemonTimeout)
	if err != nil {
		return nil, nil, err
	}
	svc := &usecase.Service{
		Auth: auth, Daemon: client,
		Packages: adapter.Packages{HTTP: outbound.NewClient(120 * time.Second), MarketplaceURL: cfg.MarketplaceAPIURL},
		Store:    &repo.Store{Pool: storage.PG, Cache: storage.Redis, Prefix: cfg.RedisPrefix, Secret: cfg.SecretKey},
		Vault:    repo.Vault{Pool: storage.PG, Keys: crypto.LocalKeys{Root: cfg.StoragePath, Cache: storage.Redis, Prefix: cfg.RedisPrefix}},
	}
	if mux != nil {
		transport.API{Service: svc, Required: required}.Register(mux)
	}
	return svc, client, nil
}
