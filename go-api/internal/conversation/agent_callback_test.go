package conversation_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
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
