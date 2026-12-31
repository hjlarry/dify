package workflow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/transport"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type workflowHTTP struct {
	t        *testing.T
	c        *consoletest.Console
	s        *workflow.Service
	key, app string
}

func serviceHost(t *testing.T, graph string) *workflowHTTP {
	c, s := executionHost(t)
	return workflowHost(t, c, s, graph)
}

func workflowHost(t *testing.T, c *consoletest.Console, s *workflow.Service, graph string) *workflowHTTP {
	req := runRequest(t, c, graph)
	key := "app-" + uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO api_tokens(app_id,tenant_id,token,type) VALUES($1,$2,$3,'app')", req.Target.App, c.Tenant, key)
	_, tokens := identity.Register(nil, c.Auth.Config, c.Storage, c.Auth.SaaS, c.Auth.Enterprise)
	l := usecase.NewLauncher(s.Worker(), 16)
	t.Cleanup(func() { l.Close(5 * time.Second) })
	transport.API{Apps: &apps.Service{Auth: c.Auth}, Service: s, Tokens: tokens, Launcher: l, Required: c.Required}.Register(c.Mux)
	c.Client.Timeout = 10 * time.Second
	return &workflowHTTP{t: t, c: c, s: s, key: key, app: req.Target.App}
}

func (h *workflowHTTP) request(method, path string, body any, want int) *http.Response {
	h.t.Helper()
	var payload io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		payload = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(h.t.Context(), method, h.c.URL+path, payload)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+h.key)
	resp, err := h.c.Client.Do(req)
	if err != nil {
		h.t.Fatal(path, err)
	}
	if resp.StatusCode != want {
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 600))
		h.t.Fatalf("%s want %d, got %d %s", path, want, resp.StatusCode, b)
	}
	return resp
}
func (h *workflowHTTP) json(method, path string, body any, want int) engine.Fields {
	h.t.Helper()
	resp := h.request(method, path, body, want)
	defer func() { _ = resp.Body.Close() }()
	var b engine.Fields
	if err := json.NewDecoder(resp.Body).Decode(&b); err != nil {
		h.t.Fatal(path, err)
	}
	return b
}
func (h *workflowHTTP) stream(method, path string, body any) []engine.Fields {
	h.t.Helper()
	resp := h.request(method, path, body, 200)
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Content-Type") != "text/event-stream; charset=utf-8" || resp.Header.Get("Cache-Control") != "no-cache" || resp.Header.Get("X-Accel-Buffering") != "no" {
		h.t.Fatal(resp.Header)
	}
	return h.frames(path, resp.Body)
}

func (h *workflowHTTP) frames(path string, body io.Reader) []engine.Fields {
	h.t.Helper()
	var out []engine.Fields
	reader := sse.NewReader(body, 1<<20)
	for {
		frame, err := reader.Next()
		if err == io.EOF {
			break
		}
		var data engine.Fields
		if err != nil || json.Unmarshal(frame.Data, &data) != nil {
			h.t.Fatal(path, err)
		}
		out = append(out, data)
	}
	return out
}

const echoGraph = `{"nodes":[{"id":"s","data":{"type":"start","title":"开始","variables":[{"label":"Text","variable":"text","type":"text-input","required":true,"max_length":64}]}},{"id":"e","data":{"type":"end","title":"结束","outputs":[{"variable":"answer","value_selector":["s","text"]}]}}],"edges":[{"source":"s","target":"e"}]}`

func TestWorkflowBlockingAndStreamParity(t *testing.T) {
	h := serviceHost(t, echoGraph)
	body := engine.Fields{"user": "visitor", "inputs": engine.Fields{"text": "你好 Go"}}
	path := "/v1/workflows/run"
	blocking := h.json("POST", path, body, 200)
	result := blocking["data"].(engine.Fields)
	if result["id"] != blocking["workflow_run_id"] || result["status"] != "succeeded" || result["outputs"].(engine.Fields)["answer"] != "你好 Go" || result["total_steps"] != float64(2) || len(result) != 10 {
		t.Fatal(result)
	}
	detail := h.json("GET", path+"/"+result["id"].(string), nil, 200)
	if detail["inputs"] == nil || detail["id"] != result["id"] || detail["status"] != "succeeded" {
		t.Fatal(detail)
	}
	body["response_mode"] = "streaming"
	stream := h.stream("POST", path, body)
	kinds := []string{}
	for _, event := range stream {
		if event["workflow_run_id"] != stream[0]["workflow_run_id"] || event["task_id"] != stream[0]["task_id"] || event["task_id"] == blocking["task_id"] {
			t.Fatal(event)
		}
		kinds = append(kinds, event["event"].(string))
	}
	if !slices.Equal(kinds, []string{"workflow_started", "text_chunk", "node_started", "node_finished", "node_started", "node_finished", "workflow_finished"}) {
		t.Fatal(kinds)
	}
	if stream[1]["data"].(engine.Fields)["text"] != "你好 Go" {
		t.Fatal(stream[1])
	}
	terminal := stream[len(stream)-1]["data"].(engine.Fields)
	if terminal["outputs"].(engine.Fields)["answer"] != "你好 Go" || terminal["total_steps"] != result["total_steps"] || terminal["workflow_id"] != result["workflow_id"] {
		t.Fatal(terminal)
	}
	for _, tc := range []struct {
		body   engine.Fields
		status int
	}{
		{engine.Fields{"inputs": engine.Fields{}}, 400}, {engine.Fields{"user": "visitor"}, 422},
		{engine.Fields{"user": "visitor", "inputs": engine.Fields{}}, 400},
		{engine.Fields{"user": "visitor", "inputs": engine.Fields{}, "response_mode": "other"}, 422},
		{engine.Fields{"user": "visitor", "inputs": engine.Fields{}, "trace_session_id": []int{1}}, 400},
	} {
		h.json("POST", path, tc.body, tc.status)
	}
	if h.json("GET", path+"/"+uuid.NewString(), nil, 404)["code"] != "not_found" {
		t.Fatal("missing run")
	}
}

func TestPinnedVersionAndReconnect(t *testing.T) {
	h := serviceHost(t, echoGraph)
	c := h.c
	pinned, draft := uuid.NewString(), uuid.NewString()
	for id, v := range map[string]string{pinned: "older", draft: "draft"} {
		pgtest.Exec(t, c.Storage.PG, `INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES($1,$2,$3,$4,'workflow',$5,$6,'{}',now())`, id, c.Tenant, h.app, c.Account, v, approvalGraph)
	}
	body := engine.Fields{"user": "A", "inputs": engine.Fields{"text": "提交申请"}}
	path := func(id string) string { return "/v1/workflows/" + id + "/run" }
	h.json("POST", path("bad"), body, 400)
	h.json("POST", path(draft), body, 400)
	h.json("POST", path(uuid.NewString()), body, 404)
	h.s.Admission.SaaS = c.Auth.SaaS
	h.s.Admission.Cloud = true
	if res := h.json("POST", path(pinned), body, 403); res["code"] != "workflow_version_execution_not_allowed" {
		t.Fatal(res)
	}
	h.s.Admission.Cloud = false
	pause := h.json("POST", path(pinned), body, 200)
	waiting := pause["data"].(engine.Fields)
	if waiting["status"] != "paused" || waiting["workflow_id"] != pinned || waiting["finished_at"] != nil {
		t.Fatal(pause)
	}
	reason := waiting["reasons"].([]any)[0].(engine.Fields)
	run := pause["workflow_run_id"].(string)
	task := pause["task_id"].(string)
	detail := "/v1/workflows/run/" + run
	if v := h.json("GET", detail, nil, 200); v["status"] != "paused" || len(v["outputs"].(engine.Fields)) != 0 {
		t.Fatal(v)
	}
	events := "/v1/workflow/" + run + "/events?include_state_snapshot=true&user="
	h.json("GET", events+"B", nil, 404)
	h.json("GET", events, nil, 400)
	first := h.stream("GET", events+"A", nil)
	if len(first) < 3 || first[0]["event"] != "workflow_started" || first[len(first)-1]["event"] != "workflow_paused" {
		t.Fatal(first)
	}
	form := first[len(first)-2]["data"].(engine.Fields)
	if form["form_token"] != reason["form_token"] || form["form_content"] != "提交申请 {{#$output.note#}}" || form["display_in_ui"] != true {
		t.Fatal(form)
	}
	read := "/v1/form/human_input/" + form["form_token"].(string)
	loaded := h.json("GET", read, nil, 200)
	if loaded["form_content"] != form["form_content"] || loaded["resolved_default_values"].(engine.Fields)["note"] != "提交申请" {
		t.Fatal(loaded)
	}
	stream := h.request("GET", events+"A&continue_on_pause=true", nil, 200)
	defer func() { _ = stream.Body.Close() }()
	reader := sse.NewReader(stream.Body, 1<<20)
	next := func() engine.Fields {
		t.Helper()
		frame, err := reader.Next()
		var obj engine.Fields
		if err != nil || json.Unmarshal(frame.Data, &obj) != nil {
			t.Fatal(err)
		}
		if obj["task_id"] != task || obj["workflow_run_id"] != run {
			t.Fatal(obj)
		}
		return obj
	}
	for next()["event"] != "workflow_paused" {
	}
	h.json("POST", read, engine.Fields{"user": "A", "action": "ok", "inputs": engine.Fields{}}, 400)
	h.json("POST", read, engine.Fields{"user": "A", "action": "unknown", "inputs": engine.Fields{"note": "yes"}}, 400)
	post := engine.Fields{"user": "A", "action": "ok", "inputs": engine.Fields{"note": "批准"}}
	h.json("POST", read, post, 200)
	kinds := []string{}
	for {
		ev := next()
		kinds = append(kinds, ev["event"].(string))
		if ev["event"] == "workflow_finished" {
			if ev["data"].(engine.Fields)["status"] != "succeeded" {
				t.Fatal(ev)
			}
			break
		}
	}
	if !slices.Contains(kinds, "human_input_form_filled") || kinds[0] != "workflow_started" {
		t.Fatal(kinds)
	}
	if _, err := reader.Next(); err != io.EOF {
		t.Fatal(err)
	}
	if v := h.json("POST", read, post, 412); v["code"] != "human_input_form_submitted" {
		t.Fatal(v)
	}
	h.json("GET", read, nil, 412)
	terminal := h.stream("GET", events+"A", nil)
	if len(terminal) != 1 || terminal[0]["task_id"] != run || terminal[0]["event"] != "workflow_finished" || terminal[0]["data"].(engine.Fields)["outputs"].(engine.Fields)["answer"] != "提交申请 批准" {
		t.Fatal(terminal)
	}
	h.json("GET", events+"B", nil, 404)
	h.json("GET", "/v1/form/human_input/unknown", nil, 404)
}

type heldCode struct {
	running chan context.Context
	release chan struct{}
}

func (h heldCode) Execute(ctx context.Context, language, code string, args engine.Fields) (engine.Fields, error) {
	h.running <- ctx
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-h.release:
		return engine.Fields{"value": "completed"}, nil
	}
}
func (heldCode) Render(context.Context, string, engine.Fields) (string, error) {
	return "", errors.New("unexpected template")
}

func TestDisconnectAndExplicitWorkflowStop(t *testing.T) {
	h := serviceHost(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"c","data":{"type":"code","code_language":"python3","code":"pass","outputs":{"value":{"type":"string"}}}},{"id":"e","data":{"type":"end","outputs":[{"variable":"output","value_selector":["c","value"]}]}}],"edges":[{"source":"s","target":"c"},{"source":"c","target":"e"}]}`)
	sandbox := heldCode{running: make(chan context.Context, 2), release: make(chan struct{}, 1)}
	h.s.Runtime.Sandbox = sandbox
	for _, stop := range []bool{false, true} {
		resp := h.request("POST", "/v1/workflows/run", engine.Fields{"user": "Alice", "inputs": engine.Fields{}, "response_mode": "streaming"}, 200)
		var event engine.Fields
		frame, err := sse.NewReader(resp.Body, 0).Next()
		_ = resp.Body.Close()
		if err != nil || json.Unmarshal(frame.Data, &event) != nil || event["event"] != "workflow_started" {
			t.Fatal(event, err)
		}
		var ctx context.Context
		select {
		case ctx = <-sandbox.running:
		case <-time.After(3 * time.Second):
			t.Fatal("node never entered")
		}
		path := "/v1/workflows/tasks/" + event["task_id"].(string) + "/stop"
		h.json("POST", path, engine.Fields{"user": "intruder"}, 200)
		id := event["workflow_run_id"].(string)
		row, err := h.s.Runs.AppRun(t.Context(), h.c.Tenant, h.app, id)
		if err != nil || row.Stopping || ctx.Err() != nil || row.Status != "running" {
			t.Fatal(row.Status, row.Stopping, err, ctx.Err())
		}
		events := "/v1/workflow/" + id + "/events?user=Alice&include_state_snapshot=true"
		sub := h.request("GET", events, nil, 200)
		reader := sse.NewReader(sub.Body, 0)
		expected := "succeeded"
		if stop {
			expected = "stopped"
			h.json("POST", path, engine.Fields{"user": "Alice"}, 200)
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("stop did not reach node")
			}
		} else {
			sandbox.release <- struct{}{}
		}
		finished := 0
		for {
			frame, err = reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil || json.Unmarshal(frame.Data, &event) != nil {
				t.Fatal(err)
			}
			if event["event"] == "workflow_finished" {
				if event["data"].(engine.Fields)["status"] != expected {
					t.Fatal(event)
				}
				finished++
			}
		}
		_ = sub.Body.Close()
		if finished != 1 || len(sandbox.running) != 0 {
			t.Fatal(finished)
		}
		h.json("POST", path, engine.Fields{"user": "Alice"}, 200)
	}
}
func TestStopPausedWorkflowHTTP(t *testing.T) {
	h := serviceHost(t, approvalGraph)
	r := h.json("POST", "/v1/workflows/run", engine.Fields{"user": "visitor", "inputs": engine.Fields{"text": "test"}}, 200)
	token := r["data"].(engine.Fields)["reasons"].([]any)[0].(engine.Fields)["form_token"].(string)
	h.json("POST", "/v1/workflows/tasks/"+r["task_id"].(string)+"/stop", engine.Fields{"user": "visitor"}, 200)
	h.json("GET", "/v1/form/human_input/"+token, nil, 412)
	events := h.stream("GET", "/v1/workflow/"+r["workflow_run_id"].(string)+"/events?user=visitor&include_state_snapshot=true", nil)
	if len(events) == 0 || events[len(events)-1]["data"].(engine.Fields)["status"] != "stopped" {
		t.Fatal(events)
	}
}

func TestWorkflowLogs(t *testing.T) {
	h := serviceHost(t, echoGraph)
	c := h.c
	const logs = "/v1/workflows/logs"
	info := h.json("GET", logs, nil, 200)
	if info["total"] != float64(0) || len(info["data"].([]any)) != 0 {
		t.Fatal(info)
	}
	run := func(user, text string) string {
		return h.json("POST", "/v1/workflows/run", engine.Fields{"user": user, "inputs": engine.Fields{"text": text}}, 200)["workflow_run_id"].(string)
	}
	first := run("a", "need%_le")
	run("visitor", "other")
	log := func(suffix string, n int) []any {
		t.Helper()
		p := h.json("GET", logs+suffix, nil, 200)
		if p["total"] != float64(n) {
			t.Fatal(suffix, p)
		}
		return p["data"].([]any)
	}
	firstPage := h.json("GET", logs+"?limit=1", nil, 200)
	if firstPage["total"] != float64(2) || firstPage["has_more"] != true || len(firstPage["data"].([]any)) != 1 {
		t.Fatal(firstPage)
	}
	if data := log("?page=3&limit=1", 2); len(data) != 0 {
		t.Fatal(data)
	}
	for _, q := range []string{"?keyword=%25_", "?keyword=NEED", "?keyword=" + first, "?created_by_end_user_session_id=a", "?keyword=need&status=succeeded"} {
		row := log(q, 1)[0].(engine.Fields)
		if row["created_by_account"] != nil || row["created_by_role"] != "end_user" || row["workflow_run"].(engine.Fields)["id"] != first || row["created_by_end_user"].(engine.Fields)["session_id"] != "a" || row["details"] != nil {
			t.Fatal(row)
		}
	}
	log("?created_at__before=2025-01-01", 0)
	log("?created_at__after=2025-01-01T00:00:00Z", 2)
	log("?created_by_account=demo@example.test", 0)
	h.json("GET", logs+"?created_by_account=other@example.test", nil, 400)
	for _, q := range []string{"?page=0", "?limit=101", "?created_at__after=invalid", "?status=paused"} {
		h.json("GET", logs+q, nil, 422)
	}
	orphan := uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO workflow_app_logs(id,tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by) VALUES($1,$2,$3,$4,$5,'installed-app','account',$6)`, orphan, c.Tenant, h.app, uuid.NewString(), uuid.NewString(), c.Account)
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by) VALUES($1,$2,$3,$4,'service-api','account',$5)`, uuid.NewString(), h.app, uuid.NewString(), first, c.Account)
	log("", 3)
	item := log("?created_by_account=demo@example.test", 1)[0].(engine.Fields)
	if item["workflow_run"] != nil || item["id"] != orphan || item["created_by_account"].(engine.Fields)["id"] != c.Account {
		t.Fatal(item)
	}
	path := "apps/" + h.app + "/workflow-app-logs"
	p := c.JSON("GET", path+"?detail=1&account_ids="+c.Account, nil, 200)
	if p["total"] != float64(1) || p["data"].([]any)[0].(engine.Fields)["details"] == nil {
		t.Fatal(p)
	}
	c.JSON("GET", path+"?account_ids=bad", nil, 422)
	c.JSON("GET", "apps/"+uuid.NewString()+"/workflow-app-logs", nil, 404)
}
