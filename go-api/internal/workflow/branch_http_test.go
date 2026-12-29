package workflow_test

import (
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

func TestWorkflowGraphonBranch(t *testing.T) {
	graph, inputs := workflowtest.Branch(t)
	h := serviceHost(t, graph)
	body := engine.Fields{"user": "visitor", "inputs": inputs, "response_mode": "blocking"}
	const path = "/v1/workflows/run"
	blocking := h.json("POST", path, body, 200)
	result := blocking["data"].(engine.Fields)
	if result["status"] != "succeeded" || result["outputs"].(engine.Fields)["answer"] != "only" || result["total_steps"] != float64(3) {
		t.Fatal(result)
	}
	body["response_mode"] = "streaming"
	frames := h.stream("POST", path, body)
	workflowtest.CheckBranch(t, frames, false)
	ids := map[any]bool{blocking["workflow_run_id"]: true, frames[0]["workflow_run_id"]: true}
	logs := h.json("GET", "/v1/workflows/logs?status=succeeded", nil, 200)
	if len(ids) != 2 || logs["total"] != float64(2) {
		t.Fatal(logs)
	}
	for _, item := range logs["data"].([]any) {
		run := item.(engine.Fields)["workflow_run"].(engine.Fields)
		if !ids[run["id"]] {
			t.Fatal(run)
		}
		detail := h.json("GET", path+"/"+run["id"].(string), nil, 200)
		if detail["outputs"].(engine.Fields)["answer"] != "only" || detail["total_steps"] != float64(3) {
			t.Fatal(detail)
		}
		delete(ids, run["id"])
	}
	if len(ids) > 0 {
		t.Fatal("missing log", ids)
	}
}
