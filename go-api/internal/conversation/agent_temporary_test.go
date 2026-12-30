package conversation_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (h *host) temporaryClient(config string) parentClient {
	h.t.Helper()
	ctx := h.t.Context()
	wf := h.s.Workflows
	wf.AgentShellEnabled = true
	config = strings.Replace(config, "{", `{"allow_temporary_agents":true,`, 1)
	turn, _ := h.callbackTurn(config)
	v, err := h.s.Store.AgentVersion(ctx, turn)
	if err != nil {
		h.t.Fatal(err)
	}
	rt, err := wf.MessageAgent(turn.ToolExecution(), h.s.Store)
	if err != nil {
		h.t.Fatal(err)
	}
	session, err := rt.Sessions.Open(ctx, v.Scope(turn))
	if err != nil {
		h.t.Fatal(err)
	}
	soul, err := run.ParseAgentSoul(config)
	if err != nil {
		h.t.Fatal(err)
	}
	res, err := rt.Resources(ctx, engine.Invocation{}, session, soul)
	if err != nil {
		h.t.Fatal(err)
	}
	req := nodes.NativeRequest{Session: session, Soul: soul, Resources: res, Calls: rt.Calls, InvokeFrom: turn.Origin}
	if rt.Tracing != nil {
		req.Tracing = rt.Tracing.PrepareAgent(ctx, session.Scope, session.Agent, "parent-session", 0)
	}
	parent, err := req.BuildApp(ctx, rt.Models, nodes.AppPrompt{Query: "PRIVATE_PARENT_QUERY"})
	if err != nil {
		h.t.Fatal(err)
	}
	native := strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := wf.BindCalls(ctx, parent.Launch, native); err != nil {
		h.t.Fatal(err)
	}
	return parentClient{host: h, owner: parent.Launch.Parent, target: uuid.NewString(), native: native, capability: agentLayer(parent, "agent_call")["capability"].(string)}
}

func (c parentClient) claimTemporary() run.CallWork {
	c.t.Helper()
	ctx := c.t.Context()
	wf := c.s.Workflows
	accepted := c.op("start", obj{"target_id": c.target, "target_kind": "temporary", "idempotency_key": uuid.NewString(), "input": "临时任务", "output_format": "boolean"})
	if accepted["kind"] != "accepted" {
		c.t.Fatal(accepted)
	}
	w, err := wf.Runs.InspectCall(ctx, accepted["call_id"].(string))
	if err != nil {
		c.t.Fatal(err)
	}
	d := wf.DecideCall(ctx, w)
	if d.Denied != "" || d.Snapshot != c.owner.ID {
		c.t.Fatal(d.Denied)
	}
	d.Lease, d.Retry = time.Minute, time.Second
	w, err = wf.Runs.ClaimCall(ctx, w, d)
	if err != nil || w.Token == "" {
		c.t.Fatal(err)
	}
	return w
}

func TestTemporaryAgentRequest(t *testing.T) {
	for _, kind := range []string{"plugin", "builtin", "assets"} {
		t.Run(kind, func(t *testing.T) {
			h := toolHost(t, nil)
			h.connectAgent(nil)
			config := nativeTools(kind)
			if kind == "assets" {
				config = nativeAssets(uuid.NewString(), uuid.NewString())
			}
			c := h.temporaryClient(config)
			w := c.claimTemporary()
			wf := h.s.Workflows
			req, err := wf.PrepareCall(t.Context(), w)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(req)
			for _, private := range []string{"PRIVATE_PARENT_QUERY", "private prompt", "manual.txt", c.owner.Conversation, c.capability, `"config_version"`, `"agent_config_version_id"`} {
				if strings.Contains(string(raw), private) {
					t.Fatal("parent state leaked into temporary app")
				}
			}
			identity := agentLayer(req, "execution_context")
			shell := agentLayer(req, "shell")
			if identity["temporary_call"].(obj)["dispatch_token"] != w.Token || identity["conversation_id"] != w.Record.Context ||
				shell["output_directory"] != "outputs/"+w.Record.Context || req.Launch != nil || agentLayer(req, "agent_call") != nil ||
				!strings.Contains(string(raw), "ONLY true or false") || !strings.Contains(string(raw), "临时任务") {
				t.Fatal("invalid temporary agent request")
			}
			if kind == "assets" && !strings.Contains(string(raw), "helper") || kind != "assets" && !strings.Contains(string(raw), "lookup") {
				t.Fatal("missing inherited resources")
			}
			n := h.count("agent_workspaces")
			h.exec("UPDATE conversations SET is_deleted=true WHERE id=$1", c.owner.Conversation)
			if _, err := wf.PrepareCall(t.Context(), w); err == nil || h.count("agent_workspaces") != n {
				t.Fatal("deleted conversation acquired a new workspace")
			}
		})
	}
}
