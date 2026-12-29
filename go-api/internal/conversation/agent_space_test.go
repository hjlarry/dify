package conversation_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const prepareSpacePath = "agent/knowledge/prepare"
const controlSpace = "38c4c395-c286-4c8e-983a-7281319f36bb"

func (h *host) spaceGateway(base string) chan knowledge.SpaceAccess {
	return h.spaceGatewayFor(base, h.req.App)
}
func (h *host) spaceGatewayFor(base, app string) chan knowledge.SpaceAccess {
	issued := make(chan knowledge.SpaceAccess, 20)
	g, err := datasets.NewSpaceGateway(base, func(_ context.Context, a knowledge.SpaceAccess) (knowledge.SpaceGrant, error) {
		if a.Control != controlSpace || a.App != app || a.Tenant != h.c.Tenant {
			return knowledge.SpaceGrant{}, knowledge.ErrSpaceDenied
		}
		issued <- a
		return knowledge.SpaceGrant{SpaceAccess: a, Token: "private-test", Trace: "trace", Space: "physical", Fingerprint: strings.Repeat("a", 64)}, nil
	}, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	h.s.Workflows.Knowledge.Spaces = g
	return issued
}

func spaceBody(c domain.AgentCaller) obj {
	if c.Kind == "" {
		c.Kind = "snapshot"
	}
	ctx := domain.AgentContext{AgentCaller: c, ModeName: c.Mode()}
	binding := obj{"id": "kb", "name": "Engineering", "description": "Guide", "control_space_id": controlSpace}
	return obj{"execution_context": ctx, "bindings": []obj{binding}}
}

func TestAgentSpaceAuthorization(t *testing.T) {
	for _, kind := range []string{"agent", "workflow"} {
		t.Run(kind, func(t *testing.T) {
			h := newHost(t, greeting)
			start := h.callbackTurn
			if kind == "workflow" {
				start = h.callbackNode
			}
			turn, c := start(nativeSpace(controlSpace))
			payload := spaceBody(c)
			cmd := obj{"command_id": uuid.NewString(), "command": "spaces"}
			payload["command"] = cmd
			call := func(want int) obj {
				t.Helper()
				data := h.inner(prepareSpacePath, "test-inner", payload, want)
				var v obj
				if json.Unmarshal(data, &v) != nil {
					t.Fatal("invalid response")
				}
				return v
			}
			h.inner(prepareSpacePath, "", payload, 404)
			if call(503)["code"] != "KNOWLEDGE_UNAVAILABLE" {
				t.Fatal("disabled")
			}
			issued := h.spaceGateway("https://example.org/api")
			local := call(200)
			if local["response_kind"] != "local" || local["headers"].(obj)["Authorization"] != nil || len(issued) != 1 {
				t.Fatal("not local")
			}
			cmd["command"], cmd["space"], cmd["query"] = "search", "kb", "hello"
			remote := call(200)
			if remote["operation"] != "retrieveEvidence" || remote["url"] != "https://example.org/api/knowledge-spaces/physical/retrieval-tests" || remote["payload"].(obj)["queryId"] != cmd["command_id"] || len(issued) != 2 {
				t.Fatal("wrong operation")
			}
			for range 2 {
				access := <-issued
				if access.Channel != kind || access.User != c.User || access.Workflow != c.Workflow {
					t.Fatal(access)
				}
			}
			cmd["path"] = "/knowledge"
			if call(400)["code"] != "KNOWLEDGE_INVALID_REQUEST" {
				t.Fatal("unexpected argument")
			}
			delete(cmd, "path")
			cmd["space"] = "other"
			if call(403)["code"] != "KNOWLEDGE_SPACE_NOT_BOUND" {
				t.Fatal("unbound")
			}
			cmd["space"] = "kb"
			bindings := payload["bindings"].([]obj)
			bindings[0]["name"] = "new"
			if call(409)["code"] != "KNOWLEDGE_CONFIG_CHANGED" {
				t.Fatal("snapshot changed")
			}
			bindings[0]["name"] = "Engineering"
			ctx := payload["execution_context"].(domain.AgentContext)
			ctx.User = uuid.NewString()
			payload["execution_context"] = ctx
			call(403)
			ctx.User = c.User
			payload["execution_context"] = ctx
			if kind == "workflow" {
				h.exec(`UPDATE workflow_agent_node_bindings SET current_snapshot_id=$1 WHERE agent_id=$2`, uuid.NewString(), c.Agent)
			} else if err := h.s.StopTask(t.Context(), turn.Caller, turn.Task); err != nil {
				t.Fatal(err)
			}
			if call(403)["code"] != "KNOWLEDGE_CONTEXT_INVALID" || len(issued) != 0 {
				t.Fatal("invalid execution issued a capability")
			}
		})
	}
}

func TestAgentChildSpaces(t *testing.T) {
	for _, kind := range []string{"dify", "temporary"} {
		t.Run(kind, func(t *testing.T) {
			h := newHost(t, greeting)
			h.credentials()
			h.connectAgent(nil)
			h.s.Workflows.AgentShellEnabled = true
			var c parentClient
			var output any = 1
			temporary := kind == "temporary"
			if temporary {
				c = h.temporaryClient(nativeSpace(controlSpace))
				output = true
			} else {
				c = h.parentClient()
				h.exec("UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE agent_id=$1", c.target, nativeSpace(controlSpace))
			}
			w, conf, auth := c.prepareChild(temporary)
			issued := h.spaceGatewayFor("https://example.org", conf.App)
			payload := spaceBody(conf.AgentCaller)
			payload["execution_context"] = conf
			payload["command"] = obj{"command_id": uuid.NewString(), "command": "spaces"}
			call := func(status int) { t.Helper(); h.inner(prepareSpacePath, "test-inner", payload, status) }
			call(403)
			c.bindChild(w, auth)
			if temporary {
				bad := conf
				bad.Temporary = nil
				payload["execution_context"] = bad
				call(403)
				bad.Temporary = &domain.TemporaryContext{ID: w.ID, Token: uuid.NewString()}
				payload["execution_context"] = bad
				call(403)
				payload["execution_context"] = conf
			}
			call(200)
			if len(issued) != 1 {
				t.Fatal("expected one grant")
			}
			grant := <-issued
			if grant.App != conf.App || grant.Channel != "agent" || grant.User != c.owner.User || grant.SourceApp != c.owner.App {
				t.Fatal("actor not scoped to original user")
			}
			payload["bindings"].([]obj)[0]["name"] = "new"
			call(409)
			payload["bindings"].([]obj)[0]["name"] = "Engineering"
			if err := h.s.Workflows.Runs.FinishCall(t.Context(), w.CallPermit, run.CallTerminal{Key: "native:1", Status: "succeeded", Output: output}); err != nil {
				t.Fatal(err)
			}
			call(403)
			if err := h.s.Workflows.Runs.CloseCallParent(t.Context(), w.Parent); err != nil {
				t.Fatal(err)
			}
			delete(payload, "command")
			payload["investigation_id"], payload["query"], payload["answer"], payload["status"] = uuid.NewString(), "why?", "answer", "completed"
			payload["attempts"] = []obj{{"command_id": uuid.NewString(), "control_space_id": controlSpace, "command": "search", "started_at_ms": 0, "elapsed_ms": 10, "outcome": "evidence", "evidence": controlSpace, "authorization_fingerprint": strings.Repeat("a", 64)}}
			h.inner(investigationPath, "test-inner", payload, 202)
			if h.count("go_agent_investigations WHERE position('dispatch_token' in convert_from(payload,'UTF8'))>0") != 0 {
				t.Fatal("dispatch token persisted")
			}
			sent := false
			h.s.Workflows.Knowledge.SendInvestigation = func(ctx context.Context, g knowledge.SpaceGrant, report knowledge.SpaceReport) error {
				sent = true
				if g.SourceApp != c.owner.App || g.App != conf.App || report.Answer != "answer" {
					t.Error("wrong report owner")
				}
				return nil
			}
			if found, err := h.s.RunInvestigation(t.Context()); err != nil || !found || !sent || h.count("go_agent_investigations WHERE state='sent'") != 1 {
				t.Fatal("missing report", found, sent, err)
			}
		})
	}
}
