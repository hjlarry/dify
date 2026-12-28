package adapter_test

import (
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestStrategyDispatch(t *testing.T) {
	d := dispatch()
	client, daemon := newClient(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		switch call.Path {
		case "management/agent_strategy":
			if call.Method != "GET" || call.Query.Get("provider") != d.ID.Name || call.Query.Get("plugin_id") != d.ID.Plugin {
				t.Error("invalid agent discovery")
			}
			decl := domain.Object{"identity": domain.Object{"name": d.ID.Name, "icon": "icon.svg"}, "strategies": []any{domain.Object{"identity": domain.Object{"name": "react"}, "parameters": []any{domain.Object{"name": "input", "required": true, "type": "string"}}}}}
			mock.Reply(w, domain.Object{"tenant_id": d.Tenant, "provider": d.ID.Name, "plugin_id": d.ID.Plugin, "plugin_unique_identifier": d.Identifier, "declaration": decl, "meta": domain.Object{"version": "0.0.2"}})
		case "dispatch/agent_strategy/invoke":
			if call.Identifier != d.Identifier || call.Plugin != d.ID.Plugin || call.Tenant != d.Tenant || call.Body["user_id"] != d.User || call.Body["app_id"] != d.App || call.Body["conversation_id"] != "cid" {
				t.Error("wrong agent owner")
			}
			expected := domain.Object{"agent_strategy_provider": d.ID.Name, "agent_strategy": "react", "agent_strategy_params": domain.Object{"input": "hello"}}
			if !reflect.DeepEqual(call.Body["data"], expected) || !reflect.DeepEqual(call.Body["context"], domain.Object{"credentials": domain.Object{"tool_credentials": domain.Object{"demo": "cid-1"}}}) {
				t.Error("invalid agent dispatch context")
			}
			mock.Send(w, domain.Object{"type": "log", "message": domain.Object{"id": "1", "label": "search"}})
			mock.Send(w, domain.Object{"type": "text", "message": domain.Object{"text": "hi"}})
			mock.Send(w, domain.Object{"type": "blob_chunk", "message": domain.Object{"id": "a", "blob": "eA==", "end": true, "total_length": 1}})
		default:
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	s, err := client.AgentStrategy(t.Context(), d.Tenant, d.ID, "react")
	if err != nil || s.ID != d.ID || s.Identifier != d.Identifier || s.Icon != "icon.svg" || len(s.Parameters) != 1 || !s.Parameters[0].Required || s.MetaVersion != "0.0.2" {
		t.Fatal(s, err)
	}
	req := domain.AgentRequest{Strategy: s, User: d.User, App: d.App, Conversation: "cid", Parameters: domain.Object{"input": "hello"}, ToolCredentials: map[string]string{"demo": "cid-1"}}
	var got []domain.ToolMessage
	emit := func(m domain.ToolMessage) error { got = append(got, m); return nil }
	if err := client.InvokeAgent(t.Context(), req, emit); err != nil || len(got) != 3 || got[0].Type != "log" || got[1].Message["text"] != "hi" || got[2].Type != "blob" || string(got[2].Message["blob"].([]byte)) != "x" {
		t.Fatal(got, err)
	}
	if _, err = client.AgentStrategy(t.Context(), uuid.NewString(), d.ID, "react"); !errors.Is(err, domain.ErrProtocol) {
		t.Fatal("foreign strategy", err)
	}
	if _, err = client.AgentStrategy(t.Context(), d.Tenant, d.ID, "missing"); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	req.Strategy.Identifier = "org/foreign:1.0"
	if err = client.InvokeAgent(t.Context(), req, emit); !errors.Is(err, domain.ErrPluginIdentity) || len(daemon.Calls()) != 4 {
		t.Fatal(err)
	}
}
