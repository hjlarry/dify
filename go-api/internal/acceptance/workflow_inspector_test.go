package acceptance_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestWorkflowOutputInspector(t *testing.T) {
	h := agentConfigHost(t, "{}")
	db := h.Storage.PG
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	app := h.JSON("POST", "apps", object{"mode": "workflow", "name": "Inspect"}, 201)["id"].(string)
	wf, run, upload, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by,created_by_role,mime_type,hash)
 VALUES ($1,$2,'local','upload/key','note.txt',123,'txt',$3,'account','text/plain','content-hash'),
 ($4,gen_random_uuid(),'local','other/key','other.txt',123,'txt',$3,'account','text/plain','other-hash')`, upload, h.Tenant, h.Account, other)
	graph := `{"nodes":[{"id":"b","data":{"title":"Begin","type":"start"}},{"id":"a","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent"}},{"id":"end","data":{"type":"end"}}]}`
	exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,graph,status,created_by_role,created_by)
 VALUES ($1,$2,$3,$4,'workflow','webhook','published',$5,'succeeded','account',$6)`, run, h.Tenant, app, wf, graph, h.Account)
	exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,node_job_config,workflow_version,agent_id,current_snapshot_id)
 VALUES($1,$2,$3,'a','roster_agent',$4,'published',$5,$6)`, h.Tenant, app, wf, `{"declared_outputs":[{"name":"asset","type":"file"},{"name":"docs","type":"array","array_item":{"type":"file"}},{"name":"memo","type":"object"},{"name":"missing","type":"string"}]}`, h.agent, h.snapshot)
	record := func(id, source, status string, index int, outputs, metadata string) {
		t.Helper()
		exec(`INSERT INTO workflow_node_executions(tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,index,node_id,node_type,title,status,outputs,execution_metadata,created_at,finished_at,created_by_role,created_by)
 VALUES ($1,$2,$3,$4,$5,$6,$7,'code','Saved title',$8,$9,$10,'2026-05-01 03:02:01.012','2026-05-01 03:02:03','account',$11)`, h.Tenant, app, wf, run, source, index, id, status, outputs, metadata, h.Account)
	}
	record("b", "workflow-run", "succeeded", 2, `{"z":1,"a":null}`, "")
	record("b", "workflow-run", "succeeded", 1, `{"old":true}`, "")
	record("b", "workflow-tool", "succeeded", 8, `{"hidden":true}`, "")
	record("not-in-graph", "workflow-run", "succeeded", 9, `{"hidden":true}`, "")
	text := strings.Repeat("答", 501)
	file := func(id string) string {
		return `{"transfer_method":"local_file","reference":"` + engine.FileReference(id) + `"}`
	}
	record("a", "workflow-run", "succeeded", 3, `{"extra":"skip","text":"`+text+`","asset":`+file(upload)+`,"docs":[`+file(other)+`,`+file(upload)+`],"memo":`+file(upload)+`}`,
		`{"attempt":2,"output_type_check":{"results":[{"name":"text","status":"failed","reason":"shape"}]},"output_check":{"results":[{"name":"text","status":"failed"},{"name":"memo","status":"failed","reason":"rule"}]}}`)
	for _, version := range []string{"draft", "published"} {
		live := version == "published"
		path := "apps/" + app + "/workflows/" + version + "/runs/" + run + "/node-outputs"
		get := func(s string) object { t.Helper(); return h.JSON("GET", path+s, nil, 200) }
		v := get("")
		nodes := v["node_outputs"].([]any)
		if v["workflow_run_id"] != run || v["workflow_run_status"] != "succeeded" || len(nodes) != 3 || nodes[2].(object)["node_status"] != "idle" {
			t.Fatal(v)
		}
		first := nodes[0].(object)
		keys := first["outputs"].([]any)
		if first["node_id"] != "b" || first["node_display_name"] != "Begin" || first["node_started_at"] != "2026-05-01T03:02:01.012000" || first["node_completed_at"] != "2026-05-01T03:02:03" || len(keys) != 2 || keys[0].(object)["name"] != "z" || keys[1].(object)["type"] != nil {
			t.Fatal(first)
		}
		detail := get("/a")
		outputs := detail["outputs"].([]any)
		if detail["node_display_name"] != "Saved title" || len(outputs) != 5 {
			t.Fatal(detail)
		}
		answer := outputs[0].(object)
		if answer["value_preview"] != strings.Repeat("答", 500)+"…" || answer["status"] != "type_check_failed" || answer["type_check"].(object)["reason"] != "shape" || answer["retried"] != float64(2) {
			t.Fatal(answer)
		}
		if get("/a/text/preview")["value"] != text || outputs[4].(object)["status"] != "not_produced" {
			t.Fatal(outputs)
		}
		docs := get("/a/docs/preview")["value"].([]any)
		if docs[0].(object)["preview_url"] != nil || !strings.Contains(docs[1].(object)["preview_url"].(string), upload) || !strings.Contains(outputs[1].(object)["value_preview"].(object)["preview_url"].(string), upload) {
			t.Fatal(docs)
		}
		memo := outputs[3].(object)
		if _, ok := memo["value_preview"].(object)["preview_url"]; ok || memo["status"] != "output_check_failed" {
			t.Fatal(memo)
		}
		for url, code := range map[string]string{path + "/a/extra/preview": "node_output_not_declared", path + "/not-in-graph": "node_not_in_workflow_run", strings.Replace(path, run, uuid.NewString(), 1): "workflow_run_not_found"} {
			if got := h.JSON("GET", url, nil, 404); got["code"] != code {
				t.Fatal(got)
			}
		}
		h.checkInspectorStream(app, run, version, live)
	}
}

func (h configHost) checkInspectorStream(app, run, version string, live bool) {
	t := h.T
	t.Helper()
	db := h.Storage.PG
	if live {
		pgtest.Exec(t, db, `UPDATE workflow_runs SET status='running' WHERE id=$1`, run)
		pgtest.Exec(t, db, `INSERT INTO go_workflow_jobs(run_id,tenant_id,app_id,task_id,payload,state,event_seq)
 VALUES($1,$2,$3,gen_random_uuid(),'','running',1)`, run, h.Tenant, app)
		pgtest.Exec(t, db, `INSERT INTO go_workflow_events(run_id,tenant_id,app_id,seq,kind,body)
 VALUES($1,$2,$3,1,'node_started','{"data":{"node_id":"b"}}')`, run, h.Tenant, app)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	path := h.URL + "/console/api/apps/" + app + "/workflows/" + version + "/runs/" + run + "/node-outputs/events"
	req, err := http.NewRequestWithContext(ctx, "GET", path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range h.Client.Jar.Cookies(req.URL) {
		if cookie.Name == "csrf_token" {
			req.Header.Set("X-CSRF-Token", cookie.Value)
		}
	}
	response, err := h.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != 200 || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal(response.Status, response.Header)
	}
	reader := sse.NewReader(response.Body, 1<<20)
	index := 0
	read := func(kind string) object {
		t.Helper()
		frame, err := reader.Next()
		var data object
		if err != nil || frame.ID != strconv.Itoa(index) || frame.Event != kind || json.Unmarshal(frame.Data, &data) != nil || strings.Contains(string(frame.Data), "private-token") {
			t.Fatal(kind, index, frame.Event, frame.ID, string(frame.Data), err)
		}
		index++
		return data
	}
	if snapshot := read("snapshot"); snapshot["workflow_run_id"] != run || snapshot["node_outputs"] == nil || snapshot["Cursor"] != nil {
		t.Fatal(snapshot)
	}
	if live {
		// Commit more than one page of changes and completion atomically.
		pgtest.Exec(t, db, `WITH finish AS (UPDATE workflow_runs SET status='partial-succeeded' WHERE id=$1),
 done AS (UPDATE go_workflow_jobs SET state='finished',event_seq=132 WHERE run_id=$1)
 INSERT INTO go_workflow_events(run_id,tenant_id,app_id,seq,kind,body)
 SELECT $1,$2,$3,i,CASE WHEN i=2 THEN 'text_chunk' ELSE 'node_finished' END,
 CASE WHEN i=3 THEN '{"data":{"node_id":"unknown"}}'::bytea ELSE '{"data":{"node_id":"b","text":"private-token"}}'::bytea END
 FROM generate_series(2,132) i`, run, h.Tenant, app)
		for range 129 {
			if node := read("node_changed"); node["node_id"] != "b" || node["node_status"] != "ready" || node["outputs"] == nil {
				t.Fatal(node)
			}
		}
	}
	want := "succeeded"
	if live {
		want = "partial-succeeded"
	}
	if final := read("workflow_run_completed"); final["workflow_run_id"] != run || final["workflow_run_status"] != want {
		t.Fatal(final)
	}
	if _, err := reader.Next(); err != io.EOF {
		t.Fatal(err)
	}
}
