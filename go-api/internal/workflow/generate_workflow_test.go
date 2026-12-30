package workflow_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const workflowPlan = `{"mode":"workflow","app_name":" Echo ","icon":"🔁","description":"生成回显","nodes":[{"id":"s","node_type":"start","label":"Input"},{"id":"e","node_type":"end","label":"Answer"}],"edges":[{"source":"s","target":"e"}],"start_inputs":[{"variable":"text","label":"Text","type":"text-input"}]}`

func echoBuilder(input engine.Fields) string {
	msgs := input["prompt_messages"].([]any)
	if len(msgs) != 2 {
		return ""
	}
	user := msgs[1].(engine.Fields)["content"].(string)
	switch {
	case strings.HasPrefix(user, "# Target node\n\nid=s,"):
		return `{"config":{"variables":[{"variable":"text","label":"Text","type":"text-input","max_length":64,"required":true}]}}`
	case strings.HasPrefix(user, "# Target node\n\nid=e,"):
		return `{"config":{"outputs":[{"variable":"answer","value_selector":["s","text"]}]}}`
	}
	return ""
}

func (h *editorHost) generateStream(input engine.Fields) []engine.Fields {
	h.t.Helper()
	b, err := json.Marshal(input)
	if err != nil {
		h.t.Fatal(err)
	}
	path := "/console/api/workflow-generate/stream"
	return h.frames(path, bytes.NewReader(h.c.Do("POST", path, "application/json", bytes.NewReader(b), 200)))
}

func TestGenerateWorkflow(t *testing.T) {
	h := newEditorResponding(t, echoBuilder)
	h.configure()
	body := editorBody()
	body["mode"] = "auto"
	h.replies <- workflowPlan
	got := h.c.JSON("POST", "workflow-generate", body, 200)
	if got["mode"] != "workflow" || got["app_name"] != "Echo" || got["message"] != "生成回显" || got["error"] != "" || got["event"] != nil || len(got["errors"].([]any)) != 0 {
		t.Fatal(got)
	}
	h.replies <- workflowPlan
	events := h.generateStream(body)
	if len(events) != 2 || events[0]["event"] != "plan" || events[0]["mode"] != "workflow" || events[1]["event"] != "result" {
		t.Fatal(events)
	}
	delete(events[1], "event")
	if !reflect.DeepEqual(events[1], got) || len(h.calls) != 6 {
		t.Fatal("stream and blocking result differ", events, len(h.calls))
	}
	graph := got["graph"].(engine.Fields)
	raw, _ := json.Marshal(graph)
	id := h.draft(string(raw))
	out := h.consoleStream("/workflows/draft/run", engine.Fields{"inputs": engine.Fields{"text": "回显"}, "workflow_id": id})
	last := out[len(out)-1]
	if last["event"] != "workflow_finished" || last["data"].(engine.Fields)["outputs"].(engine.Fields)["answer"] != "回显" {
		t.Fatal(last)
	}
	// Refinement preserves extra canvas fields and retained node configuration.
	graph["nodes"].([]any)[0].(engine.Fields)["rendererKey"] = "preserve"
	body["current_graph"] = graph
	h.replies <- strings.ReplaceAll(workflowPlan, `"label":`, `"action":"keep","label":`)
	refined := h.c.JSON("POST", "workflow-generate", body, 200)
	if refined["error"] != "" || len(h.calls) != 7 || !reflect.DeepEqual(refined["graph"], graph) {
		t.Fatal(refined, len(h.calls))
	}
}

func TestGenerateWorkflowErrors(t *testing.T) {
	h := newEditor(t)
	for _, path := range []string{"workflow-generate", "workflow-generate/stream"} {
		req := editorBody()
		h.c.JSON("POST", path, req, 422)
		req["mode"] = "workflow"
		req["current_graph"] = engine.Fields{"nodes": []any{}, "edges": []any{}}
		h.c.JSON("POST", path, req, 422)
		delete(req, "current_graph")
		for _, field := range []string{"instruction", "ideal_output"} {
			req[field] = strings.Repeat("字", 10001)
			err := h.c.JSON("POST", path, req, 400)
			if err["error"] != "Instruction is too long" || err["errors"].([]any)[0].(engine.Fields)["code"] != "INSTRUCTION_TOO_LONG" {
				t.Fatal(err)
			}
			req[field] = "示例"
		}
		req["instruction"] = "　\n  "
		if v := h.c.JSON("POST", path, req, 400); v["error"] != "Instruction is required" {
			t.Fatal(v)
		}
	}
	req := editorBody()
	req["mode"] = "workflow"
	h.c.JSON("POST", "workflow-generate", req, 400)
	check := func(count int, code string) engine.Fields {
		t.Helper()
		events := h.generateStream(req)
		if len(events) != count || events[count-1]["event"] != "result" {
			t.Fatal(events)
		}
		result := events[count-1]
		err := result["errors"].([]any)[0].(engine.Fields)
		if _, found := err["node_id"]; !found || err["code"] != code || result["error"] == "" {
			t.Fatal(result)
		}
		return result
	}
	if v := check(1, "MODEL_ERROR"); v["mode"] != nil || len(h.calls) != 0 {
		t.Fatal(v)
	}
	h.configure()
	req["instruction"] = strings.Repeat("字", 10000)
	h.replies <- `{"nodes":[]}`
	check(1, "EMPTY_PLAN")
	h.replies <- `{"nodes":[{"id":"t","node_type":"tool","tool":{"provider_id":"ghost","provider_type":"api","tool_name":"none"}}],"edges":[{"source":"t","target":"t"}]}`
	check(1, "UNKNOWN_TOOL")
	h.replies <- `{"nodes":[{"id":"s","node_type":"start"}],"edges":[{"source":"s","target":"s"}]}`
	h.replies <- `{"config":{"data":{}}}`
	h.replies <- `{"config":false}`
	if v := check(2, "INVALID_SCHEMA"); len(v["graph"].(engine.Fields)["nodes"].([]any)) != 0 {
		t.Fatal(v)
	}
	h.replies <- `{"nodes":[{"id":"s","node_type":"start"}],"edges":[{"source":"s","target":"s"}]}`
	h.replies <- `{"config":{}}`
	if v := check(2, "MISSING_TERMINAL"); len(v["graph"].(engine.Fields)["nodes"].([]any)) != 1 {
		t.Fatal(v)
	}
}
