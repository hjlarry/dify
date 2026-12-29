package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/conversation"
	chat "github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

// MCP reuses normal message and workflow admission. A server code identifies
// the app, but never substitutes for the end user that executes a tool.
type MCP struct {
	Users    identity.AppUsers
	Chats    *conversation.Service
	Launcher *execution.Launcher
}

func (s *Service) HandleMCP(ctx context.Context, m MCP, p domain.Publication, r domain.RPCRequest, version, token string) domain.View {
	if !p.Ready() {
		return r.Error(domain.MCPInvalidRequest, "App is unavailable")
	}
	switch r.Method {
	case "initialize":
		client := r.Params["clientInfo"].(map[string]any)
		name := client["name"].(string) + "@" + client["version"].(string)
		if _, err := m.Users.MCPUser(ctx, p.Tenant, p.App, p.Server, name); err != nil {
			return rpcFailure(r, err)
		}
		return r.Initialize(p.Description)
	case "tools/list":
		tools, err := p.Tools(version)
		if err != nil {
			return r.Error(domain.MCPInvalidParams, err.Error())
		}
		return r.Result(tools)
	case "ping":
		return r.Result(domain.View{})
	case "tools/call":
		session, name := p.Server, ""
		if token != "" && s.Auth.Config.Edition == "ENTERPRISE" {
			email, err := s.Auth.Enterprise.VerifyMCPIdentity(ctx, token, p.App)
			if err != nil || email == "" {
				return r.Error(domain.MCPInvalidRequest, "Forwarded identity rejected: "+commercial.ErrMCPIdentity.Error())
			}
			session, name = email, email
		}
		user, err := m.Users.MCPUser(ctx, p.Tenant, p.App, session, name)
		if err != nil {
			return rpcFailure(r, err)
		}
		if user.EndUserID == "" {
			return r.Error(domain.MCPInvalidParams, "End user not found")
		}
		args, _ := r.Params["arguments"].(map[string]any)
		if args == nil {
			args = map[string]any{}
		}
		text, data, err := m.call(ctx, p, user, args)
		if err != nil {
			return rpcFailure(r, err)
		}
		result := domain.View{"content": []domain.View{{"type": "text", "text": text}}, "isError": false}
		if version >= domain.MCPLatest && data != nil {
			result["structuredContent"] = data
		}
		return r.Result(result)
	default:
		return r.Error(domain.MCPUnknownMethod, "Method not found: "+r.Unsupported())
	}
}

func rpcFailure(r domain.RPCRequest, err error) domain.View {
	var rejection *identity.Rejection
	switch {
	case errors.Is(err, run.ErrTriggerEntry):
		out := r.Error(domain.MCPInvalidRequest, run.ErrTriggerEntry.Error())
		out["error"].(domain.View)["data"] = domain.View{"code": "trigger_workflow_service_mode_unavailable"}
		return out
	case errors.As(err, &rejection) && rejection.Status < 500:
		return r.Error(domain.MCPInvalidParams, rejection.Message)
	case errors.Is(err, chat.ErrInvalid), errors.Is(err, run.ErrActiveLimit):
		return r.Error(domain.MCPInvalidParams, err.Error())
	case errors.Is(err, run.ErrNoWorkflow), errors.Is(err, run.ErrRunConflict):
		return r.Error(domain.MCPInvalidRequest, "App is unavailable")
	default:
		return r.Error(domain.MCPInternal, "Internal server error")
	}
}

func (m MCP) call(ctx context.Context, p domain.Publication, u identity.ServiceSubject, args map[string]any) (string, map[string]any, error) {
	actor := run.Principal{Tenant: p.Tenant, App: p.App, Role: "end-user", User: u.EndUserID}
	if p.Mode == "workflow" {
		w := m.Chats.Workflows
		e, err := w.Submit(ctx, workflow.Request{Target: run.Target{Principal: actor}, Origin: "service-api", Session: u.SessionID, Inputs: args, ExpectedGraph: p.Graph})
		if err != nil {
			return "", nil, err
		}
		m.Launcher.Start(e.Owner.Run)
		sub := execution.Subscription{Reader: w, Principal: actor, ID: e.Owner.Run, Origin: e.Origin}
		response, err := sub.Wait(ctx, e)
		if err != nil {
			return "", nil, err
		}
		data := response["data"].(engine.Fields)
		outputs, _ := data["outputs"].(map[string]any)
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err = enc.Encode(data["outputs"]); err != nil {
			return "", nil, err
		}
		return pyjson.Format(b.Bytes(), false), outputs, nil
	}
	query, _ := args["query"].(string)
	inputs := maps.Clone(args)
	delete(inputs, "query")
	req := chat.Request{Caller: chat.Caller{Principal: actor, Mode: p.Mode, Origin: "service-api", Session: u.SessionID}, Inputs: inputs, Query: query, ExpectedGraph: p.Graph, ExpectedModelConfig: p.ModelConfig}
	var reply map[string]any
	var err error
	if p.Mode == "advanced-chat" {
		turn, fail := m.Chats.Chatflow(ctx, req)
		if fail != nil {
			return "", nil, fail
		}
		m.Launcher.Start(turn.Run)
		reply, err = m.Chats.FollowChatflow(ctx, turn, nil)
	} else {
		reply, err = m.Chats.Generate(ctx, req, nil)
	}
	if err != nil {
		return "", nil, err
	}
	answer, _ := reply["answer"].(string)
	return answer, map[string]any{"answer": answer}, nil
}
