package parity

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

func recoveryHost(t *testing.T) (*consoletest.Console, *workflow.Service) {
	t.Helper()
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected replay of plugin operation %s", r.URL.Path)
		w.WriteHeader(http.StatusConflict)
	}))
	t.Cleanup(daemon.Close)
	return workflowtest.Host(t, daemon.URL, "local-only")
}

// Preserve the real 0.10.0 graph, nested state, step accounting and stream
// cursor. Only the fixture's placeholder owner ids become database UUIDs.
func preparePythonPause(t *testing.T, name string) (*consoletest.Console, *workflow.Service, domain.RunOwner, string, string) {
	t.Helper()
	ctx := t.Context()
	c, s := recoveryHost(t)
	fixture := corpusFor(t)[name]
	var wf struct{ Graph json.RawMessage }
	err := json.Unmarshal(fixture.Case.Workflow, &wf)
	if err != nil {
		t.Fatal(err)
	}
	graph := string(wf.Graph)
	req := workflowtest.Request(t, c, graph)
	db := c.Storage.PG
	o := domain.RunOwner{Tenant: c.Tenant, App: req.Target.App, Run: uuid.NewString(), User: c.Account, Role: "account", Mode: "workflow"}
	if err = db.QueryRow(ctx, "SELECT workflow_id::text FROM apps WHERE id=$1", o.App).Scan(&o.Workflow); err != nil {
		t.Fatal(err)
	}
	task, pause, key, recipient, token := uuid.NewString(), uuid.NewString(), "workflow-state-"+uuid.NewString()+".json", uuid.NewString(), uuid.NewString()[:22]
	const formID = "00000000-0000-4000-8000-000000000001"
	state := strings.NewReplacer("test_app", o.App, "test_user", o.User, "test_tenant", o.Tenant, "test_workflow", o.Workflow, `"task"`, `"`+task+`"`, `"run"`, `"`+o.Run+`"`, `\"run\"`, `\"`+o.Run+`\"`).Replace(fixture.Expected.Phases[0].Pause.Object)
	pgtest.Exec(t, db, `UPDATE workflows SET version='draft',graph='{"nodes":[]}' WHERE id=$1`, o.Workflow)
	pgtest.Exec(t, db, `INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,graph,inputs,status,created_by_role,created_by,total_steps,total_tokens,outputs)
 VALUES($1,$2,$3,$4,'workflow','debugging','draft',$5,'{}','paused','account',$6,4,0,'{"answer":"opened tool result. "}')`, o.Run, o.Tenant, o.App, o.Workflow, graph, o.User)
	pgtest.Exec(t, db, `INSERT INTO workflow_pauses(id,workflow_id,workflow_run_id,state_object_key) VALUES($1,$2,$3,$4)`, pause, o.Workflow, o.Run, key)
	pgtest.Exec(t, db, `INSERT INTO workflow_pause_reasons(id,pause_id,type_,form_id,node_id,message) VALUES($1,$2,'human_input_required',$3,'review','')`, uuid.NewString(), pause, formID)
	pgtest.Exec(t, db, `INSERT INTO human_input_forms(id,tenant_id,app_id,workflow_run_id,node_id,form_kind,form_definition,rendered_content,status,expiration_time)
 VALUES($1,$2,$3,$4,'review','runtime','{"node_title":"review","inputs":[],"user_actions":[{"id":"approve","title":"Approve","button_style":"default"}],"display_in_ui":true,"default_values":{}}','Proceed?','waiting',now()+interval '1 hour')`, formID, o.Tenant, o.App, o.Run)
	pgtest.Exec(t, db, `INSERT INTO human_input_form_recipients(id,form_id,delivery_id,recipient_type,recipient_payload,access_token) VALUES($1,$2,$3,'backstage','{"TYPE":"backstage"}',$4)`, recipient, formID, uuid.NewString(), token)
	pgtest.Exec(t, db, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,"index",node_id,node_type,title,status,created_by_role,created_by,node_execution_id)
 VALUES($1,$2,$3,$4,$5,'workflow-run',4,'review','human-input','review','paused','account',$6,$7)`, uuid.NewString(), o.Tenant, o.App, o.Workflow, o.Run, o.User, formID)
	objects := s.FormService().Objects
	if err = objects.Create(ctx, key, []byte(strings.ReplaceAll(state, o.User, uuid.NewString()))); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ImportPauses(ctx, true); !errors.Is(err, domain.ErrPause) {
		t.Fatal("different owner", err)
	}
	if err = objects.Replace(ctx, key, []byte(state)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ImportPauses(ctx, false); err != nil || n != 1 {
		t.Fatal("check", n, err)
	}
	if n, err := s.ImportPauses(ctx, false); err != nil || n != 1 {
		t.Fatal("changed on check", n, err)
	}
	return c, s, o, task, token
}

func TestPythonPauseAdoption(t *testing.T) {
	_, s, o, task, token := preparePythonPause(t, "legacy_resume")
	ctx := t.Context()
	var err error
	imports := make(chan error, 6)
	for range cap(imports) {
		go func() { imports <- s.ImportPause(ctx, o.Run, true) }()
	}
	count := 0
	for range cap(imports) {
		if err = <-imports; err == nil {
			count++
		} else if !errors.Is(err, domain.ErrPause) && !errors.Is(err, domain.ErrRunConflict) {
			t.Fatal(err)
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
	if n, err := s.ImportPauses(ctx, true); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, ok, err := s.Runs.Claim(ctx, o.Run, time.Minute); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err = s.SubmitForm(ctx, o.Principal(), "debugger", token, "approve", engine.Fields{}); err != nil {
		t.Fatal(err)
	}
	// Imported jobs were already admitted by Python. No quota provider or tool
	// is registered for this operation on the replacement worker.
	fresh := *s
	fresh.Admission.Cloud = true
	if ok, err := fresh.Worker().RunOnce(ctx, o.Run); err != nil || !ok {
		t.Fatal(ok, err)
	}
	checkResumedRun(t, s, o, task)
}

func checkResumedRun(t *testing.T, s *workflow.Service, o domain.RunOwner, task string) {
	t.Helper()
	ctx := t.Context()
	row, err := s.Runs.Get(ctx, o.Principal(), o.Run)
	if err != nil || row.Status != "succeeded" || row.Task != task || row.Owner != o || row.Version != "draft" || row.Steps != 6 || row.Elapsed < 1.25 || !strings.Contains(string(row.Outputs), "opened tool result. done approve") {
		t.Fatal(row.Status, row.Error, row.Task, row.Steps, row.Elapsed, string(row.Outputs), err)
	}
	_, events := workflowtest.ReadFrames(t, s, o)
	var text strings.Builder
	for _, chunk := range events["text_chunk"] {
		text.WriteString(chunk["text"].(string))
	}
	if text.String() != "done approve" || len(events["node_started"]) != 2 || len(events["workflow_finished"]) != 1 || len(events["human_input_form_filled"]) != 1 {
		t.Fatal("duplicate output or step", text.String(), len(events["node_started"]))
	}
}

func TestPythonPauseScanRejectsIncompleteRuns(t *testing.T) {
	c, s, o, _, _ := preparePythonPause(t, "resume")
	ctx, db := t.Context(), c.Storage.PG
	// Indexing the scan by valid forms hid broken pauses from both CLI modes.
	// Even a missing pause row must leave the run visible to the operator.
	for _, tc := range []struct{ name, damage, restore string }{
		{"stop in flight", "UPDATE workflow_runs SET stop_requested_at=now() WHERE id=$1", "UPDATE workflow_runs SET stop_requested_at=NULL WHERE id=$1"},
		{"already resumed", "UPDATE workflow_pauses SET resumed_at=now() WHERE workflow_run_id=$1", "UPDATE workflow_pauses SET resumed_at=NULL WHERE workflow_run_id=$1"},
		{"wrong workflow", "UPDATE workflow_pauses SET workflow_id=workflow_run_id WHERE workflow_run_id=$1", "UPDATE workflow_pauses SET workflow_id=(SELECT workflow_id FROM workflow_runs WHERE id=$1) WHERE workflow_run_id=$1"},
		{"test delivery", "UPDATE human_input_forms SET form_kind='delivery_test' WHERE workflow_run_id=$1", "UPDATE human_input_forms SET form_kind='runtime' WHERE workflow_run_id=$1"},
		{"missing pause", "DELETE FROM workflow_pauses WHERE workflow_run_id=$1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pgtest.Exec(t, db, tc.damage, o.Run)
			for _, apply := range []bool{false, true} {
				n, err := s.ImportPauses(ctx, apply)
				if n != 0 || err == nil || !strings.Contains(err.Error(), o.Run) {
					t.Fatalf("apply=%t count=%d: %v", apply, n, err)
				}
			}
			var jobs int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM go_workflow_jobs WHERE run_id=$1", o.Run).Scan(&jobs); err != nil || jobs != 0 {
				t.Fatal(jobs, err)
			}
			if tc.restore != "" {
				pgtest.Exec(t, db, tc.restore, o.Run)
				if n, err := s.ImportPauses(ctx, false); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
		})
	}
}

// Reuse the recorded 0.10.0 executor state. Only adapt its external owner,
// completed tool's credential source and 1.21.1 invocation envelope.
func TestPythonPauseGuestBindings(t *testing.T) {
	for _, persisted := range []bool{false, true} {
		t.Run(map[bool]string{false: "object", true: "database"}[persisted], func(t *testing.T) {
			c, s, o, _, _ := preparePythonPause(t, "resume")
			ctx, db := t.Context(), c.Storage.PG
			orig := o.User
			o.Role = "end-user"
			if err := db.QueryRow(ctx, `UPDATE end_users SET type='browser' WHERE app_id=$1 RETURNING id::text`, o.App).Scan(&o.User); err != nil {
				t.Fatal(err)
			}
			var key, graph string
			if err := db.QueryRow(ctx, `SELECT p.state_object_key,r.graph FROM workflow_pauses p JOIN workflow_runs r ON r.id=p.workflow_run_id WHERE r.id=$1`, o.Run).Scan(&key, &graph); err != nil {
				t.Fatal(err)
			}
			graph = strings.Replace(graph, `"type":"tool"`, `"type":"tool","credential_source":"end_user","end_user_auth":{"purpose":"Time","allowed_credential_types":["api-key"]}`, 1)
			pgtest.Exec(t, db, `UPDATE workflows SET version='original',graph=$1 WHERE id=$2`, graph, o.Workflow)
			pgtest.Exec(t, db, `UPDATE workflow_runs SET triggered_from='app-run',version='original',created_by_role='end_user',created_by=$1,graph=$2 WHERE id=$3`, o.User, graph, o.Run)
			pgtest.Exec(t, db, `UPDATE workflow_node_executions SET created_by_role='end_user',created_by=$1 WHERE workflow_run_id=$2`, o.User, o.Run)
			pgtest.Exec(t, db, `UPDATE human_input_form_recipients SET recipient_type='standalone_web_app',recipient_payload='{"TYPE":"standalone_web_app"}' WHERE form_id IN(SELECT id FROM human_input_forms WHERE workflow_run_id=$1)`, o.Run)
			objects := s.FormService().Objects
			data, err := objects.Read(ctx, key, 128<<20)
			if err != nil {
				t.Fatal(err)
			}
			var state map[string]any
			if err = json.Unmarshal([]byte(strings.ReplaceAll(string(data), orig, o.User)), &state); err != nil {
				t.Fatal(err)
			}
			entity := state["generate_entity"].(map[string]any)["entity"].(map[string]any)
			entity["user_from"] = "end-user"
			entity["invoke_from"] = "web-app"
			selected := connection.Execution{Guest: o.Guest(), Revision: uuid.NewString(), Workflow: o.Workflow, Selections: []connection.Binding{{Node: "tool", Provider: "langgenius/time/time", ID: uuid.NewString()}}}
			set := func(selection connection.Execution) {
				entity["connection_context"] = selection
				raw, _ := json.Marshal(state)
				if err = objects.Replace(ctx, key, raw); err != nil {
					t.Fatal(err)
				}
			}
			wrong := selected
			wrong.User = uuid.NewString()
			set(wrong)
			if err = s.ImportPause(ctx, o.Run, false); !errors.Is(err, domain.ErrPause) {
				t.Fatal("invalid owner", err)
			}
			set(selected)
			if persisted {
				raw, _ := json.Marshal(wrong)
				pgtest.Exec(t, db, `UPDATE workflow_runs SET connection_context=$1 WHERE id=$2`, string(raw), o.Run)
				if err = s.ImportPause(ctx, o.Run, false); !errors.Is(err, domain.ErrPause) {
					t.Fatal("mismatched stored owner", err)
				}
				raw, _ = json.Marshal(selected)
				pgtest.Exec(t, db, `UPDATE workflow_runs SET connection_context=$1 WHERE id=$2`, string(raw), o.Run)
				old := selected
				old.Revision = uuid.NewString()
				set(old)
			}
			if err = s.ImportPause(ctx, o.Run, false); err != nil {
				t.Fatal("verify", err)
			}
			if err = s.ImportPause(ctx, o.Run, true); err != nil {
				t.Fatal("import", err)
			}
			var payload []byte
			var raw string
			if err = db.QueryRow(ctx, `SELECT j.payload,r.connection_context FROM go_workflow_jobs j JOIN workflow_runs r ON j.run_id=r.id WHERE j.run_id=$1 AND j.state='paused'`, o.Run).Scan(&payload, &raw); err != nil {
				t.Fatal(err)
			}
			var e domain.Execution
			if json.Unmarshal(payload, &e) != nil || e.Connections == nil || !e.Connections.ValidFor(o.Guest(), o.Workflow) || e.Connections.Revision != selected.Revision || !strings.Contains(raw, selected.Revision) {
				t.Fatal("wrong adopted selection")
			}
		})
	}
}
