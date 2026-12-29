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
)

const prepareSpacePath = "agent/knowledge/prepare"
const controlSpace = "38c4c395-c286-4c8e-983a-7281319f36bb"

func (h *host) spaceGateway(base string) chan knowledge.SpaceAccess {
	issued := make(chan knowledge.SpaceAccess, 20)
	g, err := datasets.NewSpaceGateway(base, func(_ context.Context, a knowledge.SpaceAccess) (knowledge.SpaceGrant, error) {
		if a.Control != controlSpace || a.App != h.req.App || a.Tenant != h.c.Tenant {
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
	ctx := domain.AgentContext{AgentCaller: c, Kind: "snapshot", ModeName: c.Mode()}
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
			} else if err := h.s.Store.StopTask(t.Context(), turn.Caller, turn.Task); err != nil {
				t.Fatal(err)
			}
			if call(403)["code"] != "KNOWLEDGE_CONTEXT_INVALID" || len(issued) != 0 {
				t.Fatal("invalid execution issued a capability")
			}
		})
	}
}
