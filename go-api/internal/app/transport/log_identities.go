package transport

import (
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) identitySearch(mux *http.ServeMux) {
	const logs = "app_log_and_annotation"
	a.handle(mux, "GET", "/apps/{app}/chat-conversations/identity-options", logs, false, a.logIdentities("chat"))
	a.handle(mux, "GET", "/apps/{app}/workflow-app-logs/identity-options", logs, false, a.logIdentities("workflow"))
	a.handle(mux, "GET", "/agent/{agent}/logs/identity-options", "", false, a.logIdentities("agent"))
}

func logKeyword(r *http.Request, compact bool) (string, error) {
	q := r.URL.Query()
	keyword := strings.TrimSpace(q.Get("keyword"))
	kind, message := "", ""
	switch {
	case !q.Has("keyword"):
		kind, message = "missing", "Field required"
	case keyword == "":
		kind, message = "string_too_short", "String should have at least 1 character"
	case utf8.RuneCountInString(keyword) > 255:
		kind, message = "string_too_long", "String should have at most 255 characters"
	default:
		return keyword, nil
	}
	detail := fmt.Sprintf(`[{"type": %q, "loc": ["keyword"], "msg": %q}]`, kind, message)
	if compact {
		detail = fmt.Sprintf(`[{"type":%q,"loc":["keyword"],"msg":%q}]`, kind, message)
	}
	return "", identity.Reject(422, "unprocessable_entity", detail)
}

func (a API) logIdentities(surface string) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		ctx := r.Context()
		keyword, inputErr := logKeyword(r, surface == "workflow")
		var mode string
		var err error
		switch surface {
		case "agent":
			sc.Agent = r.PathValue("agent")
			if err = a.Service.AgentAccess(ctx, sc, "agent_log_manage", true); err != nil {
				return err
			}
			if inputErr != nil {
				return inputErr
			}
			sc.App, err = a.Service.Apps.AgentRuntimeApplication(ctx, sc.Tenant, sc.Agent)
		case "chat":
			if inputErr != nil {
				return inputErr
			}
			mode, err = a.Service.Apps.ConsoleMode(ctx, sc)
			if err == nil && mode != "chat" && mode != "advanced-chat" && mode != "agent-chat" && mode != "agent" {
				return domain.ErrConsoleApp
			}
		case "workflow":
			mode, err = a.Service.Apps.ConsoleMode(ctx, sc)
			if err == domain.ErrConsoleApp || err == nil && mode != "workflow" {
				return identity.Reject(404, "app_not_found", "Workflow app not found.")
			}
		}
		if err != nil {
			return err
		}
		if inputErr != nil {
			return inputErr
		}
		matches, err := a.Service.Apps.LogIdentities(ctx, sc, surface, mode, keyword)
		if err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, domain.View{"data": matches})
		return nil
	}
}
