package workflow_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const instructionRoute = "instruction-generate"

func TestInitialInstruction(t *testing.T) {
	h := newEditor(t)
	h.configure()
	c := h.c
	b := editorBody()
	c.JSON("POST", instructionRoute, b, 422)
	b["flow_id"] = h.app
	c.JSON("POST", instructionRoute, b, 400)
	b["node_id"] = "code"
	c.JSON("POST", instructionRoute, b, 400)
	h.draft(`{"nodes":[{"id":"code","data":{"type":"code"}},{"id":"prompt","data":{"type":"llm"}},{"id":"reason","data":{"type":"agent"}},{"id":"start","data":{"type":"start"}}]}`)
	b["current"] = "\nfunction main({arg1, arg2}) {\n    return {\n        result: arg1 + arg2\n    }\n}\n"
	h.replies <- "code"
	if got := c.JSON("POST", instructionRoute, b, 200); got["code"] != "code" || got["language"] != "javascript" {
		t.Fatal(got)
	}
	h.next()
	b["current"] = ""
	for _, node := range []string{"reason", "prompt"} {
		b["node_id"] = node
		h.replies <- "system"
		if got := c.JSON("POST", instructionRoute, b, 200); got["prompt"] != "system" {
			t.Fatal(got)
		}
		if h.next()["prompt_messages"].([]any)[0].(engine.Fields)["content"] != generation.RulePrompt(b["instruction"].(string), true) {
			t.Fatal("node prompt")
		}
	}
	b["node_id"] = "start"
	if got := c.JSON("POST", instructionRoute, b, 200); got["error"] != "invalid node type: start" {
		t.Fatal(got)
	}
	b["node_id"] = "absent"
	c.JSON("POST", instructionRoute, b, 400)
	b["flow_id"] = uuid.NewString()
	c.JSON("POST", instructionRoute, b, 400)
}

func TestRevisionInstruction(t *testing.T) {
	h := newEditor(t)
	h.configure()
	c, db := h.c, h.c.Storage.PG
	draft := h.draft(`{"nodes":[{"id":"x","data":{"type":"code"}}]}`)
	b := editorBody()
	b["flow_id"], b["current"], b["node_id"], b["ideal_output"] = h.app, "source", "x", "ok"
	b["instruction"] = "{{#last_run#}} {{#current#}} {{#error_message#}}"
	b["model_config"].(engine.Fields)["completion_params"] = engine.Fields{"stop": []string{"STOP"}, "max_tokens": 0, "max_output_tokens": -1, "temperature": 0.25}
	revise := func() engine.Fields {
		t.Helper()
		h.replies <- "~~~\n{\"result\":\"updated\"}\n~~~"
		v := c.JSON("POST", instructionRoute, b, 200)
		if v["result"] != "updated" {
			t.Fatal(v)
		}
		req := h.next()
		if req["stop"].([]any)[0] != "STOP" || len(req["model_parameters"].(engine.Fields)) != 1 {
			t.Fatal("incorrect stop or token limits")
		}
		msgs := req["prompt_messages"].([]any)
		var payload engine.Fields
		if len(msgs) != 2 || json.Unmarshal([]byte(msgs[1].(engine.Fields)["content"].(string)), &payload) != nil || payload["ideal_output"] != "ok" {
			t.Fatal("wrong revision context")
		}
		return payload
	}
	if got := revise(); got["last_run"] != nil || got["instruction"] != "null source null" {
		t.Fatal(got)
	}
	upload, err := h.s.Knowledge.Files.Save(t.Context(), knowledge.Scope{Tenant: c.Tenant, Account: c.Account}, knowledge.FileInput{Name: "inputs.txt", Media: "text/plain", Data: []byte(`{"first":"全文","a":"complete"}`)}, false)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,inputs,error,execution_metadata,created_at)
 VALUES($1,$2,$3,$4,'single-step',1,'x','code','Run','failed','account',$5,'{"truncated":true}','boom','{"agent_log":[{"status":"ok","error":null,"data":{"id":1},"private":"skip"}],"private":"skip"}',now()-interval '1 hour')`, id, c.Tenant, h.app, draft, c.Account)
	pgtest.Exec(t, db, `INSERT INTO workflow_node_execution_offload(tenant_id,app_id,node_execution_id,type,file_id) VALUES($1,$2,$3,'inputs',$4)`, c.Tenant, h.app, id, upload.ID)
	for _, row := range [][]string{{h.app, draft, "single-step", "paused"}, {h.app, draft, "workflow-tool", "failed"}, {uuid.NewString(), draft, "single-step", "failed"}, {h.app, uuid.NewString(), "single-step", "failed"}} {
		pgtest.Exec(t, db, `INSERT INTO workflow_node_executions(tenant_id,app_id,workflow_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,inputs)
 VALUES($1,$2,$3,$4,1,'x','code','Rejected',$5,'account',$6,'{"private":"skip"}')`, c.Tenant, row[0], row[1], row[2], row[3], c.Account)
	}
	got := revise()
	last := got["last_run"].(engine.Fields)
	if last["inputs"].(engine.Fields)["first"] != "全文" || last["status"] != "failed" || len(last["agent_log"].([]any)) != 1 || !strings.HasSuffix(got["instruction"].(string), "source boom") || strings.Contains(got["instruction"].(string), "skip") {
		t.Fatal(got)
	}
	pgtest.Exec(t, db, "UPDATE upload_files SET tenant_id=$1 WHERE id=$2", uuid.NewString(), upload.ID)
	if bad := c.JSON(http.MethodPost, instructionRoute, b, 400); bad["error"] != "Could not load inputs from the last run." {
		t.Fatal(bad)
	}
	b["node_id"] = ""
	pgtest.Exec(t, db, `INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source)
 VALUES($1,$2,'{}','ask','[]',0,'answer',0,'USD','console')`, h.app, uuid.NewString())
	got = revise()
	last = got["last_run"].(engine.Fields)
	if last["query"] != "ask" || last["answer"] != "answer" || last["error"] != nil || !strings.HasSuffix(got["instruction"].(string), "source None") {
		t.Fatal(got)
	}
}
