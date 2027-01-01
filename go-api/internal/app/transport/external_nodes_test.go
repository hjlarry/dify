package transport_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

type racingResult struct {
	execution.FormStore
	finish func()
}

func (r racingResult) Suspend(ctx context.Context, j run.Job, p run.Suspension, end run.Completion) error {
	r.finish()
	return r.FormStore.Suspend(ctx, j, p, end)
}

func externalHost(t *testing.T, handler http.HandlerFunc) (*fixture, *workflow.Service, workflow.Request) {
	t.Helper()
	peer := plugintest.New(t, func(w http.ResponseWriter, r *http.Request, c plugintest.Call) { http.NotFound(w, r) })
	c, s := workflowtest.Host(t, peer.URL, plugintest.Key)
	store := &repo.Store{Pool: c.Storage.PG, Objects: s.Knowledge.Files.Objects}
	f := &fixture{t: t, db: c.Storage.PG, account: c.Account, tenant: c.Tenant, auth: c.Auth, store: store,
		apps: &usecase.Service{Auth: c.Auth, Apps: store, Vault: s.Providers.Vault, PackageStorage: store.Objects}}
	agent := strings.TrimPrefix(externalRuntime(f, handler), "/external-agents/")
	s.Runtime.Native.External = f.apps.RunExternalNode
	f.base, f.client = c.URL, c.Client
	s.ExternalCallTotals = store.ExternalCallTotals
	_, tokens := identity.Register(nil, c.Auth.Config, c.Storage, c.Auth.SaaS, c.Auth.Enterprise)
	workflowtest.RegisterHTTP(c, s, nil, f.apps, tokens)
	graph := fmt.Sprintf(`{"nodes":[{"id":"start","data":{"type":"start","variables":[{"variable":"input","type":"text-input","required":true,"max_length":100}]}},
 {"id":"task","data":{"type":"agent","title":"Invoke","version":"2","agent_node_kind":"external_a2a","agent_binding":{"binding_type":"roster_agent","agent_id":%q},"agent_task":"Hello {{#start.input#}}"}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"answer","value_selector":["task","text"]}]}}],
 "edges":[{"id":"a","source":"start","target":"task"},{"id":"b","source":"task","target":"end"}]}`, agent)
	req := workflowtest.Request(t, c, graph)
	req.Inputs = engine.Fields{"input": "Ada"}
	pgtest.Exec(t, f.db, `INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,workflow_version,node_id,agent_id,binding_type,binding_epoch,
  external_job_config,node_job_config,created_by,updated_by)
 SELECT tenant_id,id,workflow_id,'original','task',$2,'roster_agent',$3,'{"schema_version":1,"agent_task":"Hello {{#start.input#}}"}','{}',$4,$4 FROM apps WHERE id=$1`,
		req.Target.App, agent, uuid.NewString(), c.Account)
	return f, s, req
}

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalWorkflowPauseRecovery(t *testing.T) {
	for _, timing := range []string{"early", "after-restart"} {
		t.Run(timing, func(t *testing.T) {
			var sent atomic.Int32
			f, s, req := externalHost(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Message struct{ Parts []map[string]any }
				}
				if r.URL.Path != "/api/message:send" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Message.Parts) != 2 || body.Message.Parts[0]["text"] != "Hello " || body.Message.Parts[1]["text"] != "Ada" {
					t.Errorf("bad call %s %v", r.URL.Path, body)
				}
				sent.Add(1)
				w.Header().Set("Content-Type", "application/a2a+json")
				fmt.Fprint(w, `{"message":{"messageId":"answer","role":"ROLE_AGENT","contextId":"peer","parts":[{"text":"Hello back"}],"metadata":{"usage":{"totalTokens":13}}}}`)
			})
			ctx := t.Context()
			if timing == "early" {
				s.Forms = s.FormService()
				s.Forms.Store = racingResult{FormStore: s.Forms.Store, finish: func() { runExternal(f) }}
			}
			e, err := s.Submit(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			o := e.Owner
			step := func(want string) run.Run {
				t.Helper()
				if ok, err := s.Worker().RunOnce(ctx, o.Run); !ok || err != nil {
					t.Fatal(ok, err)
				}
				row, err := s.Runs.Get(ctx, o.Principal(), o.Run)
				if err != nil || row.Status != want {
					var code string
					_ = f.db.QueryRow(ctx, "SELECT coalesce(error_code,'') FROM external_agent_invocations LIMIT 1").Scan(&code)
					t.Fatal(row.Status, row.Error, err, code, sent.Load())
				}
				return row
			}
			step("paused")
			_, data := workflowtest.ReadFrames(t, s, o)
			frames := data["workflow_paused"]
			if len(frames) != 1 || len(data["human_input_required"]) != 0 {
				t.Fatal(data)
			}
			reason := frames[0]["reasons"].([]any)[0].(map[string]any)
			if reason["TYPE"] != "external_wait" || reason["wait_type"] != "dify.external_agent" || reason["node_id"] != "task" || reason["node_execution_id"] != reason["execution_id"] {
				t.Fatal(reason)
			}
			snap, err := s.Runs.StreamState(ctx, o.Principal(), o.Run, true, true)
			if err != nil || len(snap.Waits) != 1 || snap.Waits[0].ID != reason["wait_id"] || snap.Waits[0].Execution != reason["execution_id"] || snap.Waits[0].Title != "Invoke" || snap.Waits[0].Frame != reason["frame_id"] {
				t.Fatal(err, snap.Waits, reason)
			}
			if timing != "early" {
				if ok, err := s.Runs.WakeExternal(ctx); ok || err != nil {
					t.Fatal("premature wake", ok, err)
				}
				runExternal(f)
			}
			for _, want := range []bool{true, false} {
				if ok, err := s.Runs.WakeExternal(ctx); ok != want || err != nil {
					t.Fatal("wake", ok, err)
				}
			}
			// Fresh compiler, worker, and reconstructed variables after the result arrived.
			s.Cache = engine.NewCache(workflow.Compiler(), 16)
			s.Forms = nil
			row := step("succeeded")
			if sent.Load() != 1 || !strings.Contains(string(row.Outputs), "Hello back") || row.Tokens != 13 {
				t.Fatal(sent.Load(), string(row.Outputs), row.Tokens)
			}
		})
	}
}

func TestExternalWorkflowStopBeforeDispatch(t *testing.T) {
	f, s, req := externalHost(t, func(http.ResponseWriter, *http.Request) { t.Error("sent after workflow stop") })
	ctx := t.Context()
	e, err := s.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Worker().RunOnce(ctx, e.Owner.Run); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err = s.Runs.Stop(ctx, e.Owner.Principal(), e.Task); err != nil {
		t.Fatal(err)
	}
	c, err := f.store.ClaimExternal(ctx, time.Now().UTC().Add(time.Second), time.Minute, false, externalCapacity(f))
	if err != nil || c != nil {
		t.Fatal(err, c)
	}
	var state string
	if err = f.db.QueryRow(ctx, "SELECT local_state FROM external_agent_invocations WHERE workflow_run_id=$1", e.Owner.Run).Scan(&state); err != nil || state != "stopped" {
		t.Fatal(err, state)
	}
	if ok, err := s.Runs.WakeExternal(ctx); err != nil || ok {
		t.Fatal(ok, err)
	}
}

func TestExternalChatContext(t *testing.T) {
	var count atomic.Int32
	f, _, req := externalHost(t, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Message struct {
				ContextID string
				Parts     []map[string]any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		n := count.Add(1)
		if (n == 2) != (in.Message.ContextID == "thread") || len(in.Message.Parts) != 1 || in.Message.Parts[0]["raw"] != "ZXhhbXBsZQ==" {
			t.Errorf("send %d: %v", n, in)
		}
		w.Header().Set("Content-Type", "application/a2a+json")
		fmt.Fprint(w, `{"message":{"messageId":"answer","role":"ROLE_AGENT","contextId":"thread","parts":[{"raw":"YW5zd2Vy","mediaType":"text/plain","filename":"answer.txt"}]}}`)
	})
	ctx := t.Context()
	var agent string
	if err := f.db.QueryRow(ctx, "SELECT agent_id::text FROM external_agent_heads WHERE tenant_id=$1", f.tenant).Scan(&agent); err != nil {
		t.Fatal(err)
	}
	conv, epoch := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_end_user_id)
	VALUES($1,$2,'advanced-chat','Session','{}','normal','api',$3)`, conv, req.Target.App, req.Target.User)
	id := uuid.NewString()
	key := "upload_files/" + f.tenant + "/" + id + ".txt"
	if err := blob.SaveGenerated(ctx, f.store.Objects, key, []byte("example")); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, f.db, `INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,mime_type,created_by,created_by_role)
	VALUES($1,$2,'local',$3,'hello.txt',7,'txt','text/plain',$4,'end_user')`, id, f.tenant, key, req.Target.User)
	start := func() *domain.ExternalRun {
		t.Helper()
		now := time.Now().UTC()
		exec := uuid.NewString()
		v, err := f.store.StartExternal(ctx, &domain.ExternalRun{ID: uuid.NewString(), Caller: exec, Agent: agent, Message: uuid.NewString(),
			Owner:    domain.ExternalOwner{Tenant: f.tenant, Actor: req.Target.User, App: &req.Target.App, Role: "end_user", Origin: "production"},
			Identity: domain.ExecutionIdentity{ID: exec, Frame: "root", Conversation: conv, Epoch: epoch, Node: "task"},
			Parts:    []map[string]any{{"fileRef": map[string]any{"kind": "upload", "file_id": id}}}, Policy: domain.DefaultExternalPolicy(),
			Fields: []domain.ExternalOutput{{Name: "document", Kind: "file", Required: true, Children: []domain.ExternalOutput{}}},
			State:  "waiting", Remote: "unknown", Cancel: "none", Submission: "prepared", Started: now, Logical: now.Add(time.Minute),
			Job: map[string]any{"granted_upload_file_ids": []string{id}}})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := start()
	active := claimExternal(f)
	if active.Run.ID != first.ID {
		t.Fatal(active.Run.ID)
	}
	another := start()
	runExternal(f)
	busy, _, err := f.store.ReadExternal(ctx, another.Scope(), another.ID, "production")
	if err != nil || busy.Error != "context_busy" {
		t.Fatal(err, busy)
	}
	if err = f.apps.ExecuteExternal(ctx, active); err != nil {
		t.Fatal(err)
	}
	result, _, err := f.store.ReadExternal(ctx, first.Scope(), first.ID, "production")
	if err != nil || result.State != "succeeded" || result.Outputs["document"] == nil {
		t.Fatal(err, result)
	}
	var longLived bool
	if err = f.db.QueryRow(ctx, "SELECT expires_at > now()+interval '30 days' FROM external_agent_file_leases WHERE invocation_id=$1", first.ID).Scan(&longLived); err != nil || !longLived {
		t.Fatal(err, longLived)
	}
	start()
	runExternal(f)
	epoch = uuid.NewString()
	start()
	runExternal(f)
	if count.Load() != 3 {
		t.Fatal(count.Load())
	}
}

func TestExternalSingleStepWait(t *testing.T) {
	f, s, req := externalHost(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/a2a+json")
		fmt.Fprint(w, `{"message":{"messageId":"answer","role":"ROLE_AGENT","contextId":"thread","parts":[{"text":"ready"}]}}`)
	})
	f.apps.ExternalDebug = s.Runs.FinishExternalDebug
	ctx := t.Context()
	p := run.Principal{Tenant: f.tenant, App: req.Target.App, User: f.account, Role: "account"}
	pgtest.Exec(t, f.db, "UPDATE workflows SET version='draft' WHERE app_id=$1", p.App)
	pgtest.Exec(t, f.db, "UPDATE workflow_agent_node_bindings SET workflow_version='draft' WHERE app_id=$1", p.App)
	r := workflow.Request{Target: run.Target{Principal: p, Draft: true}, Origin: "debugger", Inputs: engine.Fields{"start.input": "Ada"}}
	raw, err := s.SingleNode(ctx, r, "task")
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		ID, Status string
		Workflow   string `json:"workflow_id"`
	}
	if err = json.Unmarshal(raw, &result); err != nil || result.Status != "paused" || !strings.Contains(string(raw), "external_wait") {
		t.Fatal(err, string(raw))
	}
	if ok, err := f.apps.CompleteExternalDebug(ctx); err != nil || ok {
		t.Fatal(ok, err)
	}
	runExternal(f)
	for _, want := range []bool{true, false} {
		if ok, err := f.apps.CompleteExternalDebug(ctx); err != nil || ok != want {
			t.Fatal(ok, err)
		}
	}
	var outputs string
	if err := f.db.QueryRow(ctx, "SELECT outputs FROM workflow_node_executions WHERE id=$1 AND status='succeeded'", result.ID).Scan(&outputs); err != nil || !strings.Contains(outputs, "ready") {
		t.Fatal(err, outputs)
	}
	values, err := s.Runs.DraftValues(ctx, p, []string{"task"})
	if err != nil || len(values) != 1 || values[0].Body != "\"ready\"" {
		t.Fatal(err, values)
	}
	pgtest.Exec(t, f.db, "UPDATE external_agent_heads SET enabled=false WHERE tenant_id=$1", f.tenant)
	f.call("POST", "/apps/"+p.App+"/workflows/draft/nodes/task/run", `{"inputs":{"start.input":"Ada"}}`, 400)
}
