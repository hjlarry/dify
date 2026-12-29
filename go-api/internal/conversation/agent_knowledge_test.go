package conversation_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

type limitedAgentKnowledge struct{ commercial.SaaSPort }

func (limitedAgentKnowledge) KnowledgeRateLimit(context.Context, string) (int64, error) {
	return 0, nil
}

const knowledgePath = "knowledge/retrieve"

func nativeKnowledge(id string) string {
	return strings.Replace(agentSoul, `"model":{`, `"knowledge":{"sets":[{"id":"manual","name":"Guide","datasets":[{"id":"`+id+`"}],"query":{"mode":"generated_query"},"retrieval":{"mode":"multiple","top_k":3,"score_threshold":null,"reranking_enable":false}}]},"model":{`, 1)
}

func TestAgentLegacyKnowledge(t *testing.T) {
	h := newHost(t, greeting)
	id := h.indexText("Manual", "workflow")
	_, c := h.callbackTurn(nativeKnowledge(id))
	caller := obj{"tenant_id": c.Tenant, "app_id": c.App, "user_id": c.User, "user_from": c.Role, "invoke_from": c.Origin}
	search := obj{"mode": "multiple", "top_k": 3, "reranking_enable": false}
	payload := obj{"caller": caller, "dataset_ids": []string{id, id}, "query": "  workflow  ", "retrieval": search}
	call := func(status int) obj {
		t.Helper()
		data := h.inner(knowledgePath, "test-inner", payload, status)
		var v obj
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	h.inner(knowledgePath, "", payload, 404)
	result := call(200)
	rows := result["results"].([]any)
	if len(rows) != 1 || rows[0].(obj)["content"] != "workflow" || rows[0].(obj)["metadata"].(obj)["dataset_id"] != id {
		t.Fatal(result)
	}
	usage := result["usage"].(obj)
	if len(usage) != 12 || usage["total_tokens"] != float64(0) || usage["prompt_unit_price"] != "0.0" {
		t.Fatal(usage)
	}
	caller["app_id"] = uuid.NewString()
	if call(404)["code"] != "app_not_found" {
		t.Error("app scope")
	}
	caller["app_id"] = c.App
	caller["tenant_id"] = uuid.NewString()
	if call(403)["code"] != "app_tenant_mismatch" {
		t.Error("tenant scope")
	}
	caller["tenant_id"] = c.Tenant
	caller["user_id"] = uuid.NewString()
	call(403)
	caller["user_id"] = c.User
	payload["dataset_ids"] = []string{id, uuid.NewString()}
	if call(404)["code"] != "dataset_not_found" {
		t.Error("missing dataset")
	}
	payload["dataset_ids"] = []string{id}
	search["mode"] = "single"
	call(400)
	search["mode"] = "multiple"
	payload["metadata_filtering"] = obj{"mode": "manual"}
	call(400)
	payload["metadata_filtering"] = obj{"mode": "automatic"}
	call(400)
	delete(payload, "metadata_filtering")
	search["reranking_enable"] = true
	search["reranking_mode"] = "weighted_score"
	call(400)
	search["reranking_enable"] = false
	payload["query"] = "  "
	call(400)
	payload["query"] = "workflow"
	s := h.s.Workflows.Knowledge
	s.Auth.Config.BillingEnabled = true
	s.Auth.SaaS = limitedAgentKnowledge{}
	if call(429)["code"] != "knowledge_rate_limited" {
		t.Error("rate limit")
	}
	h.exec(`UPDATE datasets SET tenant_id=$2 WHERE id=$1`, id, uuid.NewString())
	if call(403)["code"] != "dataset_tenant_mismatch" {
		t.Error("dataset scope")
	}
}

func TestAgentKnowledgeLayer(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	id := h.indexText("Manual", "workflow")
	req := h.captureAgent(nativeKnowledge(id))
	layer := agentLayer(req, "knowledge")
	set := layer["sets"].([]any)[0].(obj)
	if layer["execution_context"] != "execution_context" || set["datasets"].([]any)[0].(obj)["id"] != id || set["retrieval"].(obj)["score_threshold"] != float64(0) || set["metadata_filtering"].(obj)["mode"] != "disabled" {
		t.Fatal(layer)
	}
}

func nativeSpace(id string) string {
	return strings.Replace(agentSoul, `"model":{`, `"knowledge":{"spaces":[{"id":"kb","control_space_id":"`+id+`","name":"Engineering","description":"Guide"}]},"model":{`, 1)
}
func TestAgentKnowledgeSpaceLayer(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.s.Workflows.AgentShellEnabled = true
	id := uuid.NewString()
	req := h.captureAgent(nativeSpace(id))
	cfg := agentLayer(req, "knowledge_fs")
	spaces := cfg["spaces"].([]any)
	if len(spaces) != 1 || spaces[0].(obj)["control_space_id"] != id || cfg["shell"] != "shell" || cfg["execution_context"] != "execution_context" {
		t.Fatal(cfg)
	}
	modes, _ := agentLayer(req, "llm")["supported_modalities"].([]any)
	vision := false
	for _, v := range modes {
		if v == "vision" {
			vision = true
		}
	}
	if cfg["agent_supports_vision"] != vision {
		t.Fatal("model vision support lost")
	}
}
