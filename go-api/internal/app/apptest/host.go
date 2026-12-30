// Package apptest installs the production Console and publication handlers
// into the shared, isolated identity and workflow test host.
package apptest

import (
	"time"

	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/app/transport"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/conversation"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func Register(c *consoletest.Console, w *workflow.Service, users identity.AppUsers) (*conversation.Service, *execution.Launcher, *usecase.Service) {
	chats := conversation.New(c.Storage.PG, w)
	c.T.Cleanup(chats.Close)
	launch := execution.NewLauncher(w.Worker(), 4)
	c.T.Cleanup(func() { launch.Close(5 * time.Second) })
	svc := &usecase.Service{Auth: c.Auth, Apps: &repo.Store{Pool: c.Storage.PG, Cache: c.Storage.Redis, StoragePath: c.Auth.Config.StoragePath}, Plugins: w.Providers, Personal: w.Providers, Resources: w.Providers, Classic: w.Providers}
	if w.Providers != nil {
		svc.Vault = w.Providers.Vault
		w.Providers.GuestOAuthRoute = svc.Apps.GuestOAuthRoute
	}
	w.Personal = svc
	transport.Share{Service: svc, Auth: c.Web, Files: w.Knowledge.Files}.Register(c.Mux)
	transport.API{Service: svc, Required: c.Required, MCP: usecase.MCP{Users: users, Chats: chats, Launcher: launch}}.Register(c.Mux)
	return chats, launch, svc
}
