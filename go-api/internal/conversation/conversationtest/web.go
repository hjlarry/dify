// Package conversationtest mounts the WebApp's chat and history endpoints in integration tests.
package conversationtest

import (
	"github.com/langgenius/dify/go-api/internal/conversation"
	"github.com/langgenius/dify/go-api/internal/conversation/transport"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func RegisterWeb(c *consoletest.Console, chats *conversation.Service, launch *usecase.Launcher) {
	transport.API{WebRequired: c.Web.WebRequired, Service: chats, Launcher: launch}.RegisterWeb(c.Mux)
}
