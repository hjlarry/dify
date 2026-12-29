package conversation_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (c parentClient) prepareChild(temporary bool) (run.CallWork, domain.AgentContext, obj) {
	c.t.Helper()
	var w run.CallWork
	if temporary {
		w = c.claimTemporary()
	} else {
		w, _ = c.claim("call")
	}
	req, err := c.s.Workflows.PrepareCall(c.t.Context(), w)
	if err != nil {
		c.t.Fatal(err)
	}
	var config domain.AgentContext
	raw, _ := json.Marshal(agentLayer(req, "execution_context"))
	if err := json.Unmarshal(raw, &config); err != nil {
		c.t.Fatal(err)
	}
	return w, config, obj{"call_id": w.ID, "dispatch_token": w.Token, "run_id": strings.ReplaceAll(uuid.NewString(), "-", "")}
}

func (c parentClient) bindChild(w run.CallWork, authority obj) {
	c.t.Helper()
	if err := c.s.Workflows.Runs.StartCall(c.t.Context(), w.CallPermit, authority["run_id"].(string)); err != nil {
		c.t.Fatal(err)
	}
}

func TestAgentChildModel(t *testing.T) {
	for _, kind := range []string{"dify", "temporary"} {
		t.Run(kind, func(t *testing.T) {
			h := newHost(t, greeting)
			h.credentials()
			h.connectAgent(nil)
			temporary := kind == "temporary"
			var c parentClient
			if temporary {
				c = h.temporaryClient(agentSoul)
			} else {
				c = h.parentClient()
			}
			w, config, auth := c.prepareChild(temporary)
			req := agentModelRequest(config.AgentCaller)
			req.Caller.AgentRun = auth["run_id"].(string)
			req.Caller.Kind, req.Caller.ModeName = config.Kind, config.ModeName
			h.inner(modelPath, "test-inner", req, 403)
			c.bindChild(w, auth)
			h.inner(modelPath, "test-inner", req, 200)
			bad := req
			bad.Caller.AgentRun = uuid.NewString()
			h.inner(modelPath, "test-inner", bad, 403)
			bad = req
			bad.Caller.User = uuid.NewString()
			h.inner(modelPath, "test-inner", bad, 403)
			bad = req
			bad.Caller.Snapshot = uuid.NewString()
			h.inner(modelPath, "test-inner", bad, 403)
			bad = req
			bad.Target.Model = "other"
			h.inner(modelPath, "test-inner", bad, 404)
			if err := h.s.Workflows.Runs.StopCall(t.Context(), w.Parent, w.ID, "parent_stopped"); err != nil {
				t.Fatal(err)
			}
			h.inner(modelPath, "test-inner", req, 403)
		})
	}
}

func TestAgentCallTools(t *testing.T) {
	for _, kind := range []string{"dify", "temporary", "parent"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			h := toolHost(t, lookupMedia)
			h.connectAgent(nil)
			var c parentClient
			var config domain.AgentContext
			var auth obj
			var w run.CallWork
			if kind == "parent" {
				c = h.temporaryClient(nativeTools("builtin"))
				p := c.owner
				config.AgentCaller = domain.AgentCaller{Tenant: p.Tenant, App: p.App, Role: p.Role, User: p.User, Conversation: p.Conversation, Agent: p.Agent, Snapshot: p.Config.Snapshot, Origin: "service-api"}
				auth = obj{"capability": c.capability, "run_id": c.native}
			} else {
				if kind == "temporary" {
					c = h.temporaryClient(nativeTools("builtin"))
				} else {
					c = h.parentClient()
					h.exec("UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE agent_id=$1", c.target, nativeTools("builtin"))
				}
				w, config, auth = c.prepareChild(kind == "temporary")
				c.bindChild(w, auth)
			}
			var req domain.AgentToolRequest
			req.Caller.AgentCaller = config.AgentCaller
			req.Tool.ID, req.Tool.Provider, req.Tool.Name = "demo", "builtin", "lookup"
			req.Tool.Runtime, req.Tool.Parameters = obj{"fixed": "server"}, obj{"query": "ok"}
			raw, _ := json.Marshal(auth)
			if err := json.Unmarshal(raw, &req.Caller.Authority); err != nil {
				t.Fatal(err)
			}
			a := *req.Caller.Authority
			req.Caller.Authority.Native = uuid.NewString()
			h.inner(agentToolPath, "test-inner", req, 403)
			req.Caller.Authority = &a
			req.Caller.User = uuid.NewString()
			h.inner(agentToolPath, "test-inner", req, 403)
			req.Caller.User = config.User
			var result obj
			if err := json.Unmarshal(h.inner(agentToolPath, "test-inner", req, 200), &result); err != nil {
				t.Fatal(err)
			}
			messages := result["messages"].([]any)
			if len(messages) != 3 {
				t.Fatal(result)
			}
			id := messages[2].(obj)["meta"].(obj)["tool_file_id"].(string)
			s := h.s.Workflows
			o, err := s.OpenCallFile(ctx, a, true)
			if err != nil {
				t.Fatal(err)
			}
			f, err := s.CallContent(ctx, o, "tool_file", id)
			if err != nil || f.Name != "结果.txt" {
				t.Fatal(f.Name, err)
			}
			stored, err := s.Knowledge.Files.Store.ToolFile(ctx, c.owner.Tenant, id)
			if err != nil || stored.AgentRun != o.Native || stored.Conversation != c.owner.Conversation {
				t.Fatal("wrong producer", err)
			}
			if kind == "parent" {
				return
			}
			parent, err := s.OpenCallFile(ctx, run.FileAuthority{Capability: c.capability, Native: c.native}, true)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.CallContent(ctx, parent, "tool_file", id); err == nil {
				t.Fatal("read prior to delivery")
			}
			if _, err = s.PublishCallFile(ctx, c.owner, run.ChildIdentity{ID: w.ID, Token: w.Token, Run: o.Native}, engine.FileReference(id), nil); err != nil {
				t.Fatal(err)
			}
			if _, err = s.CallContent(ctx, parent, "tool_file", id); err != nil {
				t.Fatal(err)
			}
			if err = s.Runs.StopCall(ctx, c.owner, w.ID, "parent_stopped"); err != nil {
				t.Fatal(err)
			}
			h.inner(agentToolPath, "test-inner", req, 403)
			if h.count("tool_files") != 1 {
				t.Fatal("unauthorized tool call")
			}
		})
	}
}
