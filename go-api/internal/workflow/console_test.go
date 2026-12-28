package workflow_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (h *workflowHTTP) draft(graph string) string {
	h.t.Helper()
	id := uuid.NewString()
	pgtest.Exec(h.t, h.c.Storage.PG, `INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at)
    VALUES ($1,$2,$3,$4,'workflow','draft',$5,'{}',now())`, id, h.c.Tenant, h.app, h.c.Account, graph)
	return id
}
func (h *workflowHTTP) consoleStream(path string, body engine.Fields) []engine.Fields {
	h.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	b := h.c.Do("POST", "/console/api/apps/"+h.app+path, "application/json", bytes.NewReader(data), 200)
	return h.frames(path, bytes.NewReader(b))
}
func TestConsoleDraftStream(t *testing.T) {
	h := serviceHost(t, echoGraph)
	path := "/workflows/draft/run"
	request := engine.Fields{"inputs": engine.Fields{"text": "草稿"}, "response_mode": "blocking", "workflow_id": uuid.NewString()}
	h.c.JSON("POST", "apps/"+h.app+path, request, 400)
	id := h.draft(strings.ReplaceAll(echoGraph, "answer", "draft"))
	h.c.JSON("POST", "apps/"+h.app+path, engine.Fields{}, 400)
	h.c.JSON("POST", "apps/"+h.app+path, engine.Fields{"inputs": engine.Fields{}}, 400)
	frames := h.consoleStream(path, request)
	end := frames[len(frames)-1]["data"].(engine.Fields)
	if frames[0]["event"] != "workflow_started" || end["status"] != "succeeded" || end["workflow_id"] != id || end["outputs"].(engine.Fields)["draft"] != "草稿" {
		t.Fatal(frames)
	}
	var creator, role, origin, version string
	if err := h.c.Storage.PG.QueryRow(t.Context(), "SELECT created_by::text,created_by_role,triggered_from,version FROM workflow_runs WHERE id=$1", end["id"]).Scan(&creator, &role, &origin, &version); err != nil || creator != h.c.Account || role != "account" || origin != "debugging" || version != "draft" {
		t.Fatal(creator, role, origin, version, err)
	}
	p := domain.Principal{Tenant: h.c.Tenant, App: h.app, User: h.c.Account, Role: "account"}
	rows, err := h.s.Runs.DraftValues(t.Context(), p, []string{"s", "e", "sys"})
	saved := map[string]string{}
	for _, v := range rows {
		if v.Execution == "" || v.Initial || v.ID == "" {
			t.Fatal(v)
		}
		saved[v.Node+"."+v.Name] = v.Body
	}
	if err != nil || saved["s.text"] != "\"草稿\"" || saved["e.draft"] != saved["s.text"] || saved["sys.user_id"] != "\""+p.User+"\"" {
		t.Fatal(err, saved)
	}
	p.User = uuid.NewString()
	if other, err := h.s.Runs.DraftValues(t.Context(), p, []string{"s", "sys", "e"}); err != nil || len(other) > 0 {
		t.Fatal(err, other)
	}
	h.json("GET", "/v1/workflow/"+end["id"].(string)+"/events?user=visitor", nil, 404)
	if logs := h.json("GET", "/v1/workflows/logs", nil, 200); logs["total"] != float64(0) {
		t.Fatal(logs)
	}
}
func TestConsoleStopScope(t *testing.T) {
	h := serviceHost(t, approvalGraph)
	r := h.json("POST", "/v1/workflows/run", engine.Fields{"user": "visitor", "inputs": engine.Fields{"text": "test"}}, 200)
	other := runRequest(t, h.c, echoGraph)
	stop := func(app string) {
		h.c.JSON("POST", "apps/"+app+"/workflow-runs/tasks/"+r["task_id"].(string)+"/stop", nil, 200)
	}
	stop(other.Target.App)
	path := "/v1/workflows/run/" + r["workflow_run_id"].(string)
	if h.json("GET", path, nil, 200)["status"] != "paused" {
		t.Fatal("another app stopped the paused run")
	}
	stop(h.app)
	events := h.stream("GET", "/v1/workflow/"+r["workflow_run_id"].(string)+"/events?user=visitor&include_state_snapshot=true", nil)
	if len(events) == 0 || events[len(events)-1]["data"].(engine.Fields)["status"] != "stopped" {
		t.Fatal(events)
	}
}
