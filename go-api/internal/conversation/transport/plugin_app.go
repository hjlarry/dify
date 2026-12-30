package transport

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (a API) pluginApp(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, body fields) {
	id, _ := body["app_id"].(string)
	inputs, _ := body["inputs"].(fields)
	mode, _ := body["response_mode"].(string)
	conv, _ := body["conversation_id"].(string)
	query, _ := body["query"].(string)
	req := domain.Request{Conversation: conv, Query: query, Inputs: inputs, AutoName: true}
	if id == "" || inputs == nil || mode != "blocking" && mode != "streaming" || conv != "" && uuid.Validate(conv) != nil {
		httpserver.WriteError(w, 400, "invalid_param", "invalid payload")
		return
	}
	if v, ok := body["files"]; ok {
		items, valid := v.([]any)
		if !valid {
			httpserver.WriteError(w, 400, "invalid_param", "invalid files")
			return
		}
		for _, item := range items {
			f, ok := item.(fields)
			if !ok {
				httpserver.WriteError(w, 400, "invalid_param", "invalid files")
				return
			}
			req.Files = append(req.Files, f)
		}
	}
	target, err := a.Apps.PluginApp(r.Context(), actor.Tenant, id)
	if err != nil {
		pluginFailure(w, err)
		return
	}
	if target.Mode != "workflow" && query == "" {
		httpserver.WriteError(w, 400, "invalid_param", "missing query")
		return
	}
	sub, err := a.PluginUsers.PluginUser(r.Context(), target, actor.User)
	if err != nil {
		pluginFailure(w, err)
		return
	}
	req.Caller = domain.Caller{Principal: run.Principal{Tenant: sub.TenantID, App: sub.AppID, User: sub.EndUserID, Role: "end-user"}, Mode: sub.Mode, Session: sub.SessionID, Origin: "service-api"}
	out := pluginStream{w}
	var emit usecase.Emit
	if mode == "streaming" {
		emit = func(kind string, data json.RawMessage) error {
			if kind == "ping" {
				return nil
			}
			return out.send(data)
		}
	}
	result, err := a.runPluginApp(r.Context(), req, emit)
	if err != nil {
		if r.Context().Err() == nil {
			_ = out.frame(nil, "App invocation failed.")
		}
		return
	}
	if emit == nil {
		_ = out.send(result)
	}
}

func (a API) runPluginApp(ctx context.Context, req domain.Request, emit usecase.Emit) (any, error) {
	switch req.Mode {
	case "workflow":
		svc := a.Service.Workflows
		e, err := svc.Submit(ctx, workflow.Request{Target: run.Target{Principal: req.Principal}, Origin: req.Origin, Session: req.Session, Inputs: req.Inputs, Files: req.Files})
		if err != nil {
			return nil, err
		}
		a.Launcher.Start(e.Owner.Run)
		sub := execution.Subscription{Reader: svc, Principal: req.Principal, ID: e.Owner.Run, Origin: e.Origin}
		if emit == nil {
			return sub.Wait(ctx, e)
		}
		return nil, sub.Follow(ctx, 0, nil, func(e run.StreamEvent) error { return emit(e.Kind, e.Body) })
	case "advanced-chat":
		turn, err := a.Service.Chatflow(ctx, req)
		if err != nil {
			return nil, err
		}
		a.Launcher.Start(turn.Run)
		if turn.Fresh {
			a.Service.AutoName(turn)
		}
		return a.Service.FollowChatflow(ctx, turn, emit)
	default:
		return a.Service.Generate(ctx, req, emit)
	}
}
