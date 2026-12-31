package workflow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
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
	last := h.c.JSON("GET", "apps/"+h.app+"/workflows/draft/nodes/e/last-run", nil, 200)
	if last["status"] != "succeeded" || last["outputs"].(engine.Fields)["draft"] != "草稿" || last["created_by_account"].(engine.Fields)["id"] != h.c.Account || last["outputs_truncated"] != false {
		t.Fatal(last)
	}
	h.c.JSON("GET", "apps/"+h.app+"/workflows/draft/nodes/missing/last-run", nil, 404)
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

func TestDebugStepPersistence(t *testing.T) {
	h := serviceHost(t, echoGraph)
	p := domain.Principal{Tenant: h.c.Tenant, App: h.app, Role: "account", User: h.c.Account}
	ctx := t.Context()
	h.draft(echoGraph)
	v, err := h.s.Runs.Definition(ctx, domain.Target{Principal: p, Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	o := domain.RunOwner{Tenant: p.Tenant, App: p.App, Workflow: v.ID, Role: p.Role, User: p.User, Run: uuid.NewString(), Mode: v.Mode}
	j := domain.Job{Execution: domain.Execution{Definition: v, Owner: o, Trigger: "debugging", Task: uuid.NewString(), Session: o.User, Origin: "debugger", Inputs: json.RawMessage("{}")}}
	id := uuid.NewString()
	n := domain.NodeRecord{ID: id, Execution: id, Workflow: v.ID, App: p.App, Node: "e", Type: "end", Status: "running", Created: time.Now().UTC()}
	d := repo.DebugStep{Runs: h.s.Runs, Node: "e"}
	stale := j
	stale.Definition.Graph += " "
	if err := d.Record(ctx, stale, domain.Change{Start: &n}); err == nil {
		t.Fatal("accepted modified draft")
	}
	if err := d.Record(ctx, j, domain.Change{Start: &n}); err != nil {
		t.Fatal(err)
	}
	path := "apps/" + h.app + "/workflows/draft/nodes/e/last-run"
	if h.c.JSON("GET", path, nil, 200)["status"] != "running" {
		t.Fatal("missing start")
	}
	file := knowledge.Upload{ID: uuid.NewString(), Tenant: p.Tenant, Actor: p.User, Key: "output/example.txt", Name: "example.txt", Media: "text/plain", Size: 5}
	if err := d.CreateToolFile(ctx, j, file); err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := d.Interrupt(gone, o, "interrupted"); err != nil {
		t.Fatal(err)
	}
	if row := h.c.JSON("GET", path, nil, 200); row["status"] != "failed" || row["error"] != "interrupted" || row["id"] != id || row["finished_at"] == nil {
		t.Fatal(row)
	}
	file.ID = uuid.NewString()
	if err := d.CreateToolFile(ctx, j, file); err == nil {
		t.Fatal("created file for a finished step")
	}
	if err := d.Record(ctx, j, domain.Change{Finish: &n}); err == nil {
		t.Fatal("repeated finish")
	}
}

func TestDraftAndSingleNode(t *testing.T) {
	h := serviceHost(t, echoGraph)
	h.draft(echoGraph)
	path := "apps/" + h.app + "/workflows/draft/nodes/"
	run := func(id string, inputs engine.Fields) engine.Fields {
		t.Helper()
		return h.c.JSON("POST", path+id+"/run", engine.Fields{"inputs": inputs}, 200)
	}
	h.c.JSON("POST", path+"s/run", engine.Fields{}, 400)
	h.c.JSON("POST", path+"missing/run", engine.Fields{"inputs": engine.Fields{}}, 404)
	start := run("s", engine.Fields{"text": "第一次"})
	if start["node_id"] != "s" || start["status"] != "succeeded" || start["outputs"].(engine.Fields)["text"] != "第一次" {
		t.Fatal(start)
	}
	h.c.JSON("GET", path+"e/last-run", nil, 404)
	for _, tc := range []struct {
		inputs engine.Fields
		want   string
	}{
		{engine.Fields{}, "第一次"},
		{engine.Fields{"e.#s.text#": "临时覆盖"}, "临时覆盖"},
		{engine.Fields{"#s.text#": "覆盖二"}, "覆盖二"},
		{engine.Fields{"unknown": "ignored"}, "第一次"},
	} {
		row := run("e", tc.inputs)
		if row["status"] != "succeeded" || row["index"] != float64(1) || row["predecessor_node_id"] != nil || row["outputs"].(engine.Fields)["answer"] != tc.want || row["created_by_account"].(engine.Fields)["id"] != h.c.Account {
			t.Fatal(row)
		}
		if last := h.c.JSON("GET", path+"e/last-run", nil, 200); last["id"] != row["id"] {
			t.Fatal(row, last)
		}
	}
	var n int
	if err := h.c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM workflow_runs WHERE app_id=$1", h.app).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err := h.c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM workflow_node_executions WHERE app_id=$1 AND workflow_run_id IS NULL AND triggered_from='single-step'", h.app).Scan(&n); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	h.consoleStream("/workflows/draft/run", engine.Fields{"inputs": engine.Fields{"text": "来自整图"}})
	if got := run("e", engine.Fields{}); got["outputs"].(engine.Fields)["answer"] != "来自整图" {
		t.Fatal(got)
	}
}

func TestSingleNodeLoadsLegacyDraftFile(t *testing.T) {
	h := serviceHost(t, echoGraph)
	h.draft(echoGraph)
	c := h.c
	path := "apps/" + h.app + "/workflows/draft/nodes/"
	c.JSON("POST", path+"s/run", engine.Fields{"inputs": engine.Fields{"text": "truncated"}}, 200)
	upload, err := h.s.Knowledge.Files.Save(t.Context(), knowledge.Scope{Tenant: c.Tenant, Account: c.Account}, knowledge.FileInput{Name: "draft.txt", Media: "text/plain", Data: []byte("full text")}, false)
	if err != nil {
		t.Fatal(err)
	}
	file := uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO workflow_draft_variable_files(id,tenant_id,app_id,user_id,upload_file_id,size,value_type) VALUES($1,$2,$3,$4,$5,9,'string')", file, c.Tenant, h.app, c.Account, upload.ID)
	pgtest.Exec(t, c.Storage.PG, "UPDATE workflow_draft_variables SET file_id=$1 WHERE app_id=$2 AND node_id='s' AND name='text'", file, h.app)
	row := c.JSON("POST", path+"e/run", engine.Fields{"inputs": engine.Fields{}}, 200)
	base := "apps/" + h.app + "/workflows/draft/"
	get := func(s string) engine.Fields { t.Helper(); return c.JSON("GET", base+s, nil, 200) }
	page := get("variables?limit=1")
	if page["total"].(float64) < 2 || len(page["items"].([]any)) != 1 || get("variables?page=2")["total"] != nil {
		t.Fatal(page)
	}
	if _, ok := page["items"].([]any)[0].(engine.Fields)["value"]; ok {
		t.Fatal("metadata page sent values")
	}
	if len(get("system-variables")["items"].([]any)) == 0 {
		t.Fatal("missing system variables")
	}
	c.JSON("GET", base+"nodes/sys/variables", nil, 400)
	item := get("nodes/s/variables")["items"].([]any)[0].(engine.Fields)
	value := get("variables/" + item["id"].(string))
	if item["is_truncated"] != true || value["value"] != "truncated" || value["full_content"].(engine.Fields)["size_bytes"] != float64(9) || value["full_content"].(engine.Fields)["download_url"] == "" {
		t.Fatal(value)
	}
	other := runRequest(t, c, echoGraph)
	c.JSON("GET", "apps/"+other.Target.App+"/workflows/draft/variables/"+item["id"].(string), nil, 404)
	if row["outputs"].(engine.Fields)["answer"] != "full text" {
		t.Fatal(row)
	}
}

func TestSingleChatflowStart(t *testing.T) {
	h := serviceHost(t, echoGraph)
	id := h.draft(echoGraph)
	c := h.c
	pgtest.Exec(t, c.Storage.PG, "UPDATE apps SET mode='advanced-chat' WHERE id=$1", h.app)
	pgtest.Exec(t, c.Storage.PG, "UPDATE workflows SET type='chat' WHERE id=$1", id)
	path := "apps/" + h.app + "/workflows/draft/nodes/s/run"
	for _, q := range []string{"first", "second"} {
		c.JSON("POST", path, engine.Fields{"inputs": engine.Fields{"text": "ask"}, "query": q}, 200)
		var query string
		if err := c.Storage.PG.QueryRow(t.Context(), "SELECT value FROM workflow_draft_variables WHERE app_id=$1 AND user_id=$2 AND node_id='sys' AND name='query'", h.app, c.Account).Scan(&query); err != nil || query != "\""+q+"\"" {
			t.Fatal(query, err)
		}
	}
	var count int
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM conversations WHERE app_id=$1 AND from_account_id=$2 AND invoke_from='debugger'", h.app, c.Account).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestConsolePauseAndReconnect(t *testing.T) {
	h := serviceHost(t, approvalGraph)
	c := h.c
	h.draft(approvalGraph)
	frames := h.consoleStream("/workflows/draft/run", engine.Fields{"inputs": engine.Fields{"text": "审核草稿"}})
	last := frames[len(frames)-1]
	if last["event"] != "workflow_paused" {
		t.Fatal(last)
	}
	token := frames[len(frames)-2]["data"].(engine.Fields)["form_token"].(string)
	id := last["workflow_run_id"].(string)
	pause := "workflow/" + id + "/pause-details"
	details := c.JSON("GET", pause, nil, 200)
	if details["paused_at"] == nil || len(details["paused_nodes"].([]any)) != 1 || details["paused_nodes"].([]any)[0].(engine.Fields)["node_title"] != "审核" {
		t.Fatal(details)
	}
	events := "workflow/" + id + "/events?include_state_snapshot=true"
	read := func() []engine.Fields {
		t.Helper()
		return h.frames(events, bytes.NewReader(c.Do("GET", "/console/api/"+events, "", nil, 200)))
	}
	snapshot := read()
	var hasDetails bool
	for _, ev := range snapshot {
		data, _ := ev["data"].(engine.Fields)
		if ev["event"] == "node_finished" && data["node_id"] == "s" {
			hasDetails = data["inputs"].(engine.Fields)["text"] == "审核草稿" && data["outputs"].(engine.Fields)["text"] == "审核草稿"
		}
	}
	if !hasDetails || snapshot[len(snapshot)-2]["data"].(engine.Fields)["form_token"] != token {
		t.Fatal(snapshot)
	}
	path := "form/human_input/" + token
	h.json("GET", "/v1/"+path, nil, 404)
	form := c.JSON("GET", path, nil, 200)
	if form["rendered_content"] != "审核草稿 {{#$output.note#}}" || form["node_title"] != "审核" || form["default_values"].(engine.Fields)["note"] != "审核草稿" {
		t.Fatal(form)
	}
	c.JSON("POST", path, engine.Fields{"action": "bad", "inputs": engine.Fields{"note": "yes"}}, 400)
	body := engine.Fields{"action": "ok", "inputs": engine.Fields{"note": "批准"}}
	c.JSON("POST", path, body, 200)
	c.JSON("POST", path, body, 412)
	c.JSON("GET", path, nil, 412)
	replay := read()
	done := replay[len(replay)-1]
	if done["event"] != "workflow_finished" || done["data"].(engine.Fields)["status"] != "succeeded" {
		t.Fatal(done)
	}
	if after := c.JSON("GET", pause, nil, 200); after["paused_at"] != nil || len(after["paused_nodes"].([]any)) != 0 {
		t.Fatal(after)
	}
	if snapshot = read(); len(snapshot) != 1 || snapshot[0]["task_id"] != id {
		t.Fatal(snapshot)
	}
	other := h.json("POST", "/v1/workflows/run", engine.Fields{"user": "visitor", "inputs": engine.Fields{"text": "published"}}, 200)
	c.JSON("GET", "workflow/"+other["workflow_run_id"].(string)+"/events?include_state_snapshot=true", nil, 404)
	web := other["data"].(engine.Fields)["reasons"].([]any)[0].(engine.Fields)["form_token"].(string)
	c.JSON("GET", "form/human_input/"+web, nil, 404)
	if _, err := h.s.Runs.AccountRun(t.Context(), c.Tenant, uuid.NewString(), id); err == nil {
		t.Fatal("allowed replay by another account")
	}
}

func TestConsoleHistory(t *testing.T) {
	h := serviceHost(t, echoGraph)
	c := h.c
	h.draft(echoGraph)
	path := "apps/" + h.app + "/workflow-runs"
	get := func(query string, want int) engine.Fields { t.Helper(); return c.JSON("GET", path+query, nil, want) }
	for range 3 {
		h.consoleStream("/workflows/draft/run", engine.Fields{"inputs": engine.Fields{"text": "draft"}})
	}
	live := h.json("POST", "/v1/workflows/run", engine.Fields{"user": "visitor", "inputs": engine.Fields{"text": "live"}}, 200)["workflow_run_id"].(string)
	pgtest.Exec(t, c.Storage.PG, "UPDATE workflow_runs SET created_at=now()-interval '2 hours' WHERE app_id=$1", h.app)
	suffix := "?limit=1"
	seen := map[string]bool{}
	for i := range 3 {
		page := get(suffix, 200)
		if len(page["data"].([]any)) != 1 || page["has_more"] != (i < 2) {
			t.Fatal(page)
		}
		row := page["data"].([]any)[0].(engine.Fields)
		id := row["id"].(string)
		if row["created_by_account"].(engine.Fields)["id"] != c.Account || seen[id] || id == live {
			t.Fatal(row)
		}
		seen[id] = true
		suffix = "?limit=1&last_id=" + id
	}
	if len(get(suffix, 200)["data"].([]any)) != 0 {
		t.Fatal("extra page")
	}
	for _, bad := range []string{"?limit=101", "?triggered_from=webhook", "?status=paused", "?last_id=" + live, "/count?time_range=-5m", "/count?time_range=123456789012345d"} {
		get(bad, 400)
	}
	if counts := get("/count?time_range=7D&status=succeeded", 200); counts["total"] != float64(3) || counts["succeeded"] != counts["total"] || counts["partial_succeeded"] != float64(0) {
		t.Fatal(counts)
	}
	if counts := get("/count?time_range=30m", 200); counts["total"] != float64(0) {
		t.Fatal(counts)
	}
	if page := get("?triggered_from=app-run", 200); page["data"].([]any)[0].(engine.Fields)["id"] != live {
		t.Fatal(page)
	}
	row := get("/"+live, 200)
	if row["created_by_end_user"].(engine.Fields)["session_id"] != "visitor" || row["outputs"].(engine.Fields)["answer"] != "live" || row["graph"] == nil || row["inputs"] == nil {
		t.Fatal(row)
	}
	other := runRequest(t, c, echoGraph)
	c.JSON("GET", "apps/"+other.Target.App+"/workflow-runs/"+live, nil, 404)
}

type traceAccess struct {
	commercial.EnterprisePort
	denied string
}

func (a traceAccess) CheckAccess(_ context.Context, tenant, account, scene, kind, id string) (bool, error) {
	return tenant != "" && account != "" && scene == "app_create_and_management" && kind == "app" && id != a.denied, nil
}

func TestConsoleNodeTraces(t *testing.T) {
	h := serviceHost(t, echoGraph)
	c := h.c
	response := h.json("POST", "/v1/workflows/run", engine.Fields{"user": "visitor", "inputs": engine.Fields{"text": "value"}}, 200)
	run := response["workflow_run_id"].(string)
	path := "apps/" + h.app + "/workflow-runs/" + run + "/node-executions"
	rows := c.JSON("GET", path, nil, 200)["data"].([]any)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	end := rows[1].(engine.Fields)
	if end["node_id"] != "e" || end["outputs"].(engine.Fields)["answer"] != "value" {
		t.Fatal(end)
	}
	old := `{"__dify_retry_history":[{"retry_index":1,"inputs":{"value":true},"process_data":{},"outputs":{},"error":"retry","elapsed_time":1.44,"execution_metadata":{"n":1},"created_at":123,"finished_at":124},{"retry_index":999}],"visible":true}`
	pgtest.Exec(t, c.Storage.PG, "UPDATE workflow_node_executions SET node_type='tool',process_data=$2 WHERE id=$1", end["id"], old)
	other := runRequest(t, c, echoGraph)
	child := uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,workflow_run_id,"index",node_id,node_type,title,
        status,created_by_role,created_by,node_execution_id,triggered_from_workflow_id,triggered_from_node_execution_id,process_data)
        SELECT $1,n.tenant_id,a.id,a.workflow_id,'workflow-tool',n.workflow_run_id,1,'c','start','Child','succeeded',n.created_by_role,n.created_by,
        $2,n.workflow_id,n.node_execution_id,'{"workflow_tool_invocation_id":"private","workflow_tool_root_app_id":"private","x":1}'
        FROM workflow_node_executions n JOIN apps a ON a.id=$3 WHERE n.id=$4`, child, child, other.Target.App, end["id"])
	rows = c.JSON("GET", path, nil, 200)["data"].([]any)
	if len(rows) != 3 || rows[1].(engine.Fields)["retry_index"] != float64(1) || rows[1].(engine.Fields)["status"] != "retry" || rows[1].(engine.Fields)["id"] != end["id"].(string)+":retry:1" || len(rows[2].(engine.Fields)["process_data"].(engine.Fields)) != 1 {
		t.Fatal(rows)
	}
	children := path + "/" + end["id"].(string) + "/children"
	nested := c.JSON("GET", children, nil, 200)["data"].([]any)
	if len(nested) != 1 || nested[0].(engine.Fields)["node_execution_id"] != child || len(nested[0].(engine.Fields)["process_data"].(engine.Fields)) != 1 {
		t.Fatal(nested)
	}
	c.JSON("GET", "apps/"+other.Target.App+"/workflow-runs/"+run+"/node-executions/"+end["id"].(string)+"/children", nil, 404)
	c.Auth.Enterprise = traceAccess{c.Auth.Enterprise, other.Target.App}
	c.Auth.Config.RBACEnabled = true
	c.JSON("GET", path, nil, 200)
	if denied := c.JSON("GET", children, nil, 403); denied["code"] != "forbidden" || denied["message"] != "You do not have permission to view this tool's internal execution details." || denied["data"] != nil {
		t.Fatal("unexpected internal trace response", denied)
	}
}

func TestDraftContainerExecution(t *testing.T) {
	const graph = `{"nodes":[
    {"id":"s","data":{"type":"start"}},
    {"id":"each","data":{"type":"iteration","iterator_selector":["s","items"],"output_selector":["copy","output"],"is_parallel":true,"parallel_nums":2,"start_node_id":"begin"}},
    {"id":"begin","data":{"type":"iteration-start","iteration_id":"each"}},
    {"id":"copy","data":{"type":"variable-aggregator","iteration_id":"each","variables":[["each","item"]]}},
    {"id":"repeat","data":{"type":"loop","loop_count":2,"start_node_id":"open"}},
    {"id":"open","data":{"type":"loop-start","loop_id":"repeat"}},
    {"id":"stop","data":{"type":"loop-end","loop_id":"repeat"}},
    {"id":"after","data":{"type":"code"}}],
    "edges":[{"source":"s","target":"each"},{"source":"begin","target":"copy"},{"source":"each","target":"repeat"},{"source":"open","target":"stop"},{"source":"repeat","target":"after"}]}`
	h := serviceHost(t, echoGraph)
	c := h.c
	id := h.draft(graph)
	const secret = "private-upstream-value"
	inputs := engine.Fields{"input_selector": []any{secret, "B"}}
	req := workflow.Request{Target: domain.Target{Principal: domain.Principal{Tenant: c.Tenant, App: h.app, User: c.Account, Role: "account"}, Draft: true}, Origin: "debugger", Inputs: inputs}
	e, err := h.s.RunContainer(t.Context(), req, "each", "iteration")
	if err != nil {
		t.Fatal(err)
	}
	var payload []byte
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT payload FROM go_workflow_jobs WHERE run_id=$1", e.Owner.Run).Scan(&payload); err != nil || bytes.Contains(payload, []byte(secret)) {
		t.Fatal(err, "debug state was not sealed")
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE workflows SET graph=$2 WHERE id=$1", id, echoGraph)
	if row := executeJob(t, h.s, e); row.Status != "succeeded" {
		t.Fatal(row.Status, row.Error)
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE workflows SET graph=$2 WHERE id=$1", id, graph)
	body := engine.Fields{"inputs": inputs}
	frames := h.consoleStream("/workflows/draft/iteration/nodes/each/run", body)
	var result []any
	for _, ev := range frames {
		data := ev["data"].(engine.Fields)
		switch ev["event"] {
		case "iteration_completed":
			result = data["outputs"].(engine.Fields)["output"].([]any)
		case "node_started":
			if data["node_id"] != "copy" {
				t.Fatal("unrelated node ran", ev)
			}
		}
	}
	if len(result) != 2 || result[0] != secret || result[1] != "B" {
		t.Fatal(frames)
	}
	c.JSON("POST", "apps/"+h.app+"/workflows/draft/loop/nodes/each/run", body, 400)
	c.JSON("POST", "apps/"+h.app+"/advanced-chat/workflows/draft/iteration/nodes/each/run", body, 404)
	pgtest.Exec(t, c.Storage.PG, "UPDATE apps SET mode='advanced-chat' WHERE id=$1", h.app)
	pgtest.Exec(t, c.Storage.PG, "UPDATE workflows SET type='chat' WHERE id=$1", id)
	frames = h.consoleStream("/advanced-chat/workflows/draft/loop/nodes/repeat/run", engine.Fields{"inputs": engine.Fields{}})
	if frames[len(frames)-1]["data"].(engine.Fields)["status"] != "succeeded" {
		t.Fatal(frames)
	}
	var count int
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM workflow_node_executions WHERE app_id=$1 AND (triggered_from<>'single-step' OR node_id IN ('s','after'))", h.app).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestDraftVariableWrites(t *testing.T) {
	h := serviceHost(t, echoGraph)
	c := h.c
	h.draft(echoGraph)
	p := domain.Principal{Tenant: c.Tenant, User: c.Account, Role: "account", App: h.app}
	path := "apps/" + h.app + "/workflows/draft/"
	c.JSON("POST", path+"nodes/s/run", engine.Fields{"inputs": engine.Fields{"text": "original"}}, 200)
	values, err := h.s.Runs.DraftValues(t.Context(), p, []string{"s"})
	if err != nil || len(values) != 1 {
		t.Fatal(err, values)
	}
	stale := values[0]
	variable := path + "variables/" + stale.ID
	patch := func(value any, want int) engine.Fields {
		t.Helper()
		return c.JSON("PATCH", variable, engine.Fields{"value": value}, want)
	}
	patch(false, 400)
	updated := patch("replacement", 200)
	if updated["edited"] != true || updated["value"] != "replacement" {
		t.Fatal(updated)
	}
	if _, err := h.s.EditVariable(t.Context(), p, stale, nil, "stale"); !errors.Is(err, domain.ErrDraftConflict) {
		t.Fatal("overwrote a committed edit", err)
	}
	row := c.JSON("POST", path+"nodes/e/run", engine.Fields{"inputs": engine.Fields{}}, 200)
	if row["outputs"].(engine.Fields)["answer"] != "replacement" {
		t.Fatal(row)
	}
	restored := c.JSON("PUT", variable+"/reset", nil, 200)
	if restored["value"] != "original" || restored["edited"] != false {
		t.Fatal(restored)
	}
	c.JSON("PATCH", variable, engine.Fields{"name": "removed"}, 200)
	c.JSON("PUT", variable+"/reset", nil, 204)
	c.JSON("GET", variable, nil, 404)
	c.JSON("DELETE", path+"nodes/sys/variables", nil, 400)
	c.JSON("DELETE", path+"nodes/e/variables", nil, 204)
	if rows := c.JSON("GET", path+"nodes/e/variables", nil, 200); len(rows["items"].([]any)) != 0 {
		t.Fatal(rows)
	}
	for _, item := range c.JSON("GET", path+"system-variables", nil, 200)["items"].([]any) {
		obj := item.(engine.Fields)
		switch obj["name"] {
		case "user_id":
			c.JSON("PATCH", path+"variables/"+obj["id"].(string), engine.Fields{"value": "fake"}, 400)
			c.JSON("PUT", path+"variables/"+obj["id"].(string)+"/reset", nil, 400)
		case "files":
			c.JSON("DELETE", path+"variables/"+obj["id"].(string), nil, 204)
		}
	}
	c.JSON("DELETE", path+"variables", nil, 204)
	if list := c.JSON("GET", path+"variables", nil, 200); list["total"] != float64(0) {
		t.Fatal(list)
	}
}

func TestDraftResetSources(t *testing.T) {
	h := serviceHost(t, echoGraph)
	id := h.draft(echoGraph)
	c := h.c
	path := "apps/" + h.app + "/workflows/draft/"
	start := c.JSON("POST", path+"nodes/s/run", engine.Fields{"inputs": engine.Fields{"text": "base"}}, 200)
	url := func(node, name string) string {
		t.Helper()
		var id string
		if err := c.Storage.PG.QueryRow(t.Context(), "SELECT id::text FROM workflow_draft_variables WHERE app_id=$1 AND user_id=$2 AND node_id=$3 AND name=$4", h.app, c.Account, node, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return path + "variables/" + id
	}
	pgtest.Exec(t, c.Storage.PG, `UPDATE workflows SET conversation_variables='{"a":{"id":"a","value_type":"number","name":"counter","value":5}}' WHERE id=$1`, id)
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO workflow_draft_variables(app_id,user_id,node_id,name,description,selector,value_type,value,visible,editable,node_execution_id)
        VALUES($1,$2,'conversation','counter','','["conversation","counter"]','number','1',true,true,NULL),
        ($1,$2,'s','credential','','["s","credential"]','secret','"private"',true,true,$3)`, h.app, c.Account, start["id"])
	variable := url("conversation", "counter")
	c.JSON("PATCH", variable, engine.Fields{"value": 15}, 200)
	if value := c.JSON("PUT", variable+"/reset", nil, 200); value["value"] != float64(5) || value["edited"] != false {
		t.Fatal(value)
	}
	token := url("s", "credential")
	if secret := c.JSON("GET", token, nil, 200); secret["value"] == "private" {
		t.Fatal("exposed secret")
	}
	c.JSON("PUT", token+"/reset", nil, 409)
	u, err := h.s.Knowledge.Files.Save(t.Context(), knowledge.Scope{Tenant: c.Tenant, Account: c.Account}, knowledge.FileInput{Name: "note.txt", Media: "text/plain", Data: []byte("content")}, false)
	if err != nil {
		t.Fatal(err)
	}
	file := url("sys", "files")
	patch := func(id string, want int) engine.Fields {
		t.Helper()
		return c.JSON("PATCH", file, engine.Fields{"value": []any{engine.Fields{"type": "document", "transfer_method": "local_file", "upload_file_id": id}}}, want)
	}
	patch(uuid.NewString(), 400)
	if obj := patch(u.ID, 200); obj["value_type"] != "array[file]" || obj["value"].([]any)[0].(engine.Fields)["related_id"] != u.ID {
		t.Fatal(obj)
	}
	if obj := c.JSON("PUT", file+"/reset", nil, 200); len(obj["value"].([]any)) != 0 {
		t.Fatal(obj)
	}
}

func TestConsoleHumanInputPreview(t *testing.T) {
	h := serviceHost(t, approvalGraph)
	h.draft(approvalGraph)
	c := h.c
	path := "apps/" + h.app + "/workflows/draft/"
	form := path + "human-input/nodes/r/form/"
	c.JSON("POST", form+"preview", engine.Fields{}, 400)
	inputs := engine.Fields{"#s.text#": "看一下"}
	body := engine.Fields{"inputs": inputs, "form_inputs": engine.Fields{"note": "确认"}, "action": "ok"}
	preview := c.JSON("POST", form+"preview", body, 200)
	if preview["form_id"] != "r" || preview["form_token"] != nil || preview["expiration_time"] != nil || preview["resolved_default_values"].(engine.Fields)["note"] != "看一下" || preview["form_content"] != "看一下 {{#$output.note#}}" {
		t.Fatal(preview)
	}
	c.JSON("POST", form+"run", engine.Fields{"inputs": inputs, "action": "bad", "form_inputs": engine.Fields{}}, 400)
	if n := len(c.JSON("GET", path+"nodes/r/variables", nil, 200)["items"].([]any)); n != 0 {
		t.Fatal(n)
	}
	outputs := c.JSON("POST", form+"run", body, 200)
	if outputs["__action_id"] != "ok" || outputs["__action_value"] != "批准" || outputs["__rendered_content"] != "看一下 确认" {
		t.Fatal(outputs)
	}
	row := c.JSON("POST", path+"nodes/e/run", engine.Fields{"inputs": engine.Fields{}}, 200)
	if row["outputs"].(engine.Fields)["answer"] != outputs["__rendered_content"] {
		t.Fatal(row)
	}
	var count int
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM human_input_forms)+(SELECT count(*) FROM go_workflow_form_mail)+(SELECT count(*) FROM workflow_runs)").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	c.JSON("POST", path+"human-input/nodes/s/form/preview", engine.Fields{}, 400)
	pgtest.Exec(t, c.Storage.PG, "UPDATE apps SET mode='advanced-chat' WHERE id=$1", h.app)
	pgtest.Exec(t, c.Storage.PG, "UPDATE workflows SET type='chat' WHERE app_id=$1", h.app)
	chat := "apps/" + h.app + "/advanced-chat/workflows/draft/human-input/nodes/r/form/"
	c.JSON("POST", chat+"preview", body, 200)
	c.JSON("POST", chat+"run", body, 200)
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM conversations").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestConsoleHumanInputDeliveryTest(t *testing.T) {
	method := uuid.NewString()
	graph := strings.Replace(approvalGraph, `"type":"email"`, `"type":"email","id":"`+method+`","enabled":false`, 1)
	graph = strings.Replace(graph, `"subject":"审核"`, `"subject":"{{ node_title }} {{recipient_email}}"`, 1)
	h := serviceHost(t, graph)
	h.draft(graph)
	c, s := h.c, h.s
	path := "apps/" + h.app + "/workflows/draft/human-input/nodes/r/delivery-test"
	body := engine.Fields{"delivery_method_id": method, "inputs": engine.Fields{"#s.text#": "确认"}}
	c.JSON("POST", path, body, 400)
	s.Forms = s.FormService()
	s.Forms.WebURL = "https://test.example.org"
	sent := make(chan []string, 10)
	s.Forms.Mail = sendFormMessage(func(_ context.Context, id, to, subject, html string) error {
		sent <- []string{id, to, subject, html}
		return nil
	})
	s.Admission.SaaS = c.Auth.SaaS
	s.Admission.Cloud = true
	c.JSON("POST", path, body, 400)
	s.Admission.Cloud = false
	body["delivery_method_id"] = uuid.NewString()
	c.JSON("POST", path, body, 400)
	body["delivery_method_id"] = method
	if obj := c.JSON("POST", path, body, 200); len(obj) != 0 {
		t.Fatal(obj)
	}
	if len(sent) != 1 {
		t.Fatal("deliveries", len(sent))
	}
	m := <-sent
	var recipient, token string
	var n, queued int
	if err := c.Storage.PG.QueryRow(t.Context(), `SELECT r.id::text,r.access_token,count(*) over(),(SELECT count(*) FROM go_workflow_form_mail)
 FROM human_input_forms f JOIN human_input_form_recipients r ON f.id=r.form_id WHERE f.form_kind='delivery_test' AND f.workflow_run_id IS NULL AND r.recipient_type='email_member'`).Scan(&recipient, &token, &n, &queued); err != nil {
		t.Fatal(err)
	}
	if n != 1 || queued != 0 || m[0] != recipient || m[1] != "demo@example.test" || m[2] != "审核 demo@example.test" || !strings.Contains(m[3], "确认") || token == "" || !strings.Contains(m[3], s.Forms.WebURL+"/form/"+token) {
		t.Fatal(n, queued, m)
	}
	h.json("GET", "/v1/form/human_input/"+token+"?user=visitor", nil, 404)
}
