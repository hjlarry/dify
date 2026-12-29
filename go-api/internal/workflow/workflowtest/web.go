package workflowtest

import (
	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/transport"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func RegisterWeb(c *consoletest.Console, w *workflow.Service, launch *usecase.Launcher, svc *apps.Service) {
	transport.API{Apps: svc, WebRequired: c.Web.WebRequired, Service: w, Launcher: launch}.RegisterWeb(c.Mux)
}
