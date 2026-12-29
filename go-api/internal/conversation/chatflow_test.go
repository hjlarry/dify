package conversation_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/conversation"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/repo"
	"github.com/langgenius/dify/go-api/internal/conversation/transport"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type obj = map[string]any

const greeting = `{"nodes":[{"id":"s","data":{"title":"Start","type":"start","variables":[{"variable":"name","label":"Name","type":"text-input","required":true}]}},{"id":"a","data":{"title":"Answer","type":"answer","answer":"{{#s.name#}}，{{#sys.query#}}（{{#sys.dialogue_count#}}）"}}],"edges":[{"source":"s","target":"a"}]}`

type host struct {
	t                      *testing.T
	c                      *consoletest.Console
	s                      *conversation.Service
	req                    domain.Request
	key, version, passport string
}

func newHost(t *testing.T, graph string) *host {
	t.Helper()
	return pluginHost(t, graph, nil)
}
func pluginHost(t *testing.T, graph string, handle func(http.ResponseWriter, mock.Call) bool) *host {
	t.Helper()
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if handle != nil && handle(w, c) {
			return
		}
		if !mock.Model(w, c) {
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: 5 * time.Second})
	models, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	datasets := knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{Models: models, Vault: models.Vault, Embedding: client, TokenCounter: client, Generator: client, RankClient: client})
	t.Cleanup(datasets.Close)
	w := &workflow.Service{Providers: models, Client: client, Knowledge: datasets, Cache: engine.NewCache(workflow.Compiler(), 16)}
	w.Runs.Pool = c.Storage.PG
	w.Admission.Store = w.Runs
	s := conversation.New(c.Storage.PG, w)
	t.Cleanup(s.Close)
	h := &host{t: t, c: c, s: s, key: "app-" + uuid.NewString(), version: uuid.NewString()}

	_, tokens := identity.Register(nil, c.Auth.Config, c.Storage, c.Auth.SaaS, c.Auth.Enterprise)
	launcher := execution.NewLauncher(w.Worker(), 16)
	t.Cleanup(func() { launcher.Close(5 * time.Second) })
	transport.API{Service: s, WebRequired: c.Web.WebRequired, InnerKey: "test-inner", Tokens: tokens, Launcher: launcher, Apps: &apps.Service{Auth: c.Auth}, Required: c.Required}.Register(c.Mux)
	c.Client.Timeout = 10 * time.Second
	c.Start()
	c.Login()
	app, user := uuid.NewString(), uuid.NewString()
	h.req = domain.Request{Caller: domain.Caller{Principal: run.Principal{Tenant: c.Tenant, App: app, User: user, Role: "end-user"},
		Session: "visitor", Mode: "advanced-chat", Origin: "service-api"}, Inputs: obj{"name": "小王"}, Query: "你好"}
	h.exec(`INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES($1,$2,$3,'Chat','advanced-chat',true,true)`, app, c.Tenant, h.version)
	h.exec(`INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES($1,$2,$3,$4,'chat','original',$5,'{"opening_statement":"Hello"}',now())`, h.version, c.Tenant, app, c.Account, graph)
	h.exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'service_api','visitor')`, user, c.Tenant, app)
	h.exec(`INSERT INTO api_tokens(app_id,tenant_id,token,type) VALUES($1,$2,$3,'app')`, app, c.Tenant, h.key)
	return h
}

func (h *host) exec(query string, args ...any) {
	h.t.Helper()
	pgtest.Exec(h.t, h.c.Storage.PG, query, args...)
}
func (h *host) count(table string) int {
	h.t.Helper()
	var n int
	if err := h.c.Storage.PG.QueryRow(h.t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}
func (h *host) run(turn domain.Turn) run.Run {
	h.t.Helper()
	ctx := h.t.Context()
	worker := h.s.Workflows.Worker()
	if ok, err := worker.RunOnce(ctx, turn.Run); err != nil || !ok {
		h.t.Fatal(ok, err)
	}
	result, err := h.s.Workflows.Runs.Get(ctx, turn.Principal, turn.Run)
	if err != nil {
		h.t.Fatal(err)
	}
	return result
}

func TestChatflowAdmission(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	r, s := h.req, h.s
	h.exec("ALTER TABLE go_workflow_jobs ADD CONSTRAINT reject_job CHECK(false)")
	if _, err := s.Chatflow(ctx, r); err == nil {
		t.Fatal("expected queue rejection")
	}
	h.exec("ALTER TABLE go_workflow_jobs DROP CONSTRAINT reject_job")
	for _, name := range []string{"messages", "conversations", "workflow_runs", "go_workflow_jobs"} {
		if h.count(name) != 0 {
			t.Fatal("partial admission", name)
		}
	}
	first, err := s.Chatflow(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Fresh || first.Round != 1 || first.Created.IsZero() {
		t.Fatal(first)
	}
	prior, err := s.Store.Conversation(ctx, r.Caller, first.Conversation)
	var in obj
	if err != nil || prior.Name != "你好" || prior.Introduction != "Hello" || json.Unmarshal(prior.Inputs, &in) != nil || len(in) != 1 || in["name"] != "小王" {
		t.Fatal(prior, err)
	}
	s.Workflows.Admission.MaxActive = 1
	if _, err = s.Chatflow(ctx, r); !errors.Is(err, run.ErrActiveLimit) || h.count("messages") != 1 || h.count("conversations") != 1 {
		t.Fatal(err)
	}
	if row := h.run(first); row.Status != "succeeded" || row.Owner.Conversation != first.Conversation || !strings.Contains(string(row.Outputs), "小王，你好（1）") {
		t.Fatal(row.Status, row.Error, row.Owner, string(row.Outputs))
	}
	h.verifyMessage(first, "normal", "小王，你好（1）")
	r.Conversation = first.Conversation
	r.Query = "再见\x00"
	second, err := s.Chatflow(ctx, r)
	if err != nil || second.Fresh || second.Round != 2 || second.Query != "再见" || second.Message == first.Message {
		t.Fatal(second, err)
	}
	if row := h.run(second); row.Status != "succeeded" || !strings.Contains(string(row.Outputs), "再见（2）") {
		t.Fatal(row.Status, row.Error, string(row.Outputs))
	}
	h.verifyMessage(second, "normal", "小王，再见（2）")
	h.exec("UPDATE conversations SET status='completed' WHERE id=$1", first.Conversation)
	if _, err = s.Chatflow(ctx, r); !errors.Is(err, domain.ErrCompleted) {
		t.Fatal(err)
	}
	h.exec("UPDATE conversations SET status='normal' WHERE id=$1", first.Conversation)
	other := uuid.NewString()
	h.exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'service_api','different')`, other, r.Tenant, r.App)
	r.User, r.Session = other, "different"
	if _, err = s.Store.Conversation(ctx, r.Caller, r.Conversation); !errors.Is(err, domain.ErrConversation) {
		t.Fatal(err)
	}
	r.Origin = "web-app"
	if _, err = s.Chatflow(ctx, r); !errors.Is(err, domain.ErrConversation) {
		t.Fatal(err)
	}
	r.Origin = "service-api"
	if _, err = s.Chatflow(ctx, r); !errors.Is(err, domain.ErrConversation) {
		t.Fatal(err)
	}
	if h.count("messages") != 2 || h.count("conversations") != 1 {
		t.Fatal("admitted another user's conversation")
	}
	r.Conversation = ""
	fresh, err := s.Chatflow(ctx, r)
	if err != nil || !fresh.Fresh || fresh.Round != 1 || fresh.Conversation == first.Conversation {
		t.Fatal(fresh, err)
	}
	if n := h.count("messages"); n != 3 {
		t.Fatal(n)
	}
}

func TestChatTurnRevalidation(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	r := h.req
	initial, err := h.s.Chatflow(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	h.run(initial)
	r.Conversation = initial.Conversation
	start := func() domain.Turn {
		t.Helper()
		turn, _, err := h.s.Store.Prepare(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		turn.Inputs = json.RawMessage("{}")
		return turn
	}
	begin := h.begin
	a, b := start(), start()
	done := make(chan error, 2)
	go func() { done <- begin(a) }()
	go func() { done <- begin(b) }()
	first, second := <-done, <-done
	if first != nil || second != nil {
		if first != nil && second != nil || !errors.Is(errors.Join(first, second), domain.ErrChanged) {
			t.Fatal(first, second)
		}
	} else {
		t.Fatal("two turns claimed the same dialogue number")
	}
	f := uuid.NewString()
	h.exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by_role,created_by) VALUES($1,$2,'local','tmp','photo.jpg',10,'jpg','end_user',$3)`, f, r.Tenant, r.User)
	turn := start()
	turn.Files = []engine.File{{Type: "image", TransferMethod: "local_file", Reference: f}}
	h.exec("UPDATE upload_files SET created_by=$2 WHERE id=$1", f, uuid.NewString())
	if err := begin(turn); !errors.Is(err, domain.ErrFile) || h.count("messages") != 2 {
		t.Fatal(err)
	}
	h.exec("UPDATE upload_files SET created_by=$2 WHERE id=$1", f, r.User)
	if err := begin(turn); err != nil || h.count("message_files") != 1 {
		t.Fatal(err)
	}
	r.Origin = "web-app"
	r.Parent = initial.Message
	branch := start()
	if branch.Round != 2 {
		t.Fatal(branch.Round)
	}
	r.Parent = uuid.NewString()
	if _, _, err := h.s.Store.Prepare(ctx, r); !errors.Is(err, domain.ErrParent) {
		t.Fatal(err)
	}
	h.exec("UPDATE conversations SET is_deleted=true WHERE id=$1", initial.Conversation)
	if err := begin(branch); !errors.Is(err, domain.ErrConversation) {
		t.Fatal(err)
	}
}

const approval = `{"nodes":[
 {"id":"s","data":{"title":"Start","type":"start"}},
 {"id":"a","data":{"title":"Answer","type":"answer","answer":"前：{{#sys.query#}}。"}},
 {"id":"r","data":{"type":"human-input","title":"审核","form_content":"确认吗？","delivery_methods":[{"type":"webapp"}],"user_actions":[{"id":"ok","title":"同意"}]}},
 {"id":"z","data":{"type":"answer","answer":"后：{{#r.__action_value#}}。"}}
 ],"edges":[{"source":"s","target":"a"},{"source":"a","target":"r"},{"source":"r","sourceHandle":"ok","target":"z"}]}`

func (h *host) verifyMessage(turn domain.Turn, status, answer string) {
	h.t.Helper()
	var state, body, meta string
	if err := h.c.Storage.PG.QueryRow(h.t.Context(), `SELECT status,answer,coalesce(message_metadata,'') FROM messages WHERE id=$1 AND workflow_run_id=$2 AND conversation_id=$3`, turn.Message, turn.Run, turn.Conversation).Scan(&state, &body, &meta); err != nil {
		h.t.Fatal(err)
	}
	var info obj
	if state != status || body != answer || json.Unmarshal([]byte(meta), &info) != nil || info["usage"] == nil {
		h.t.Fatal(state, body, meta)
	}
}

func TestChatflowMessageResume(t *testing.T) {
	h := newHost(t, approval)
	ctx := t.Context()
	h.req.Inputs = obj{}
	turn, err := h.s.Chatflow(ctx, h.req)
	if err != nil {
		t.Fatal(err)
	}
	row := h.run(turn)
	if row.Status != "paused" {
		t.Fatal(row.Status, row.Error)
	}
	h.verifyMessage(turn, "paused", "前：你好。")
	form := func() obj {
		t.Helper()
		page, err := h.s.Messages(ctx, turn.Caller, turn.Conversation, "", 20)
		if err != nil {
			t.Fatal(err)
		}
		contents := page["data"].([]obj)[0]["extra_contents"].([]obj)
		if len(contents) != 1 || contents[0]["workflow_run_id"] != turn.Run || contents[0]["type"] != "human_input" {
			t.Fatal(page)
		}
		return contents[0]
	}
	waiting := form()
	def := waiting["form_definition"].(obj)
	if waiting["submitted"] != false || def["form_token"] == nil || def["node_title"] != "审核" || def["form_version"] != "1" {
		t.Fatal(waiting)
	}
	h.exec(`UPDATE human_input_forms SET status='expired' WHERE workflow_run_id=$1`, turn.Run)
	if got := form(); got["form_definition"].(obj)["form_token"] != nil {
		t.Fatal(got)
	}
	h.exec(`UPDATE human_input_forms SET status='waiting' WHERE workflow_run_id=$1`, turn.Run)
	h.approve(turn)
	filled := form()
	if filled["submitted"] != true || filled["form_definition"].(obj)["form_token"] != nil || filled["form_submission_data"].(obj)["action_text"] != "同意" {
		t.Fatal(filled)
	}
	if row = h.run(turn); row.Status != "succeeded" {
		t.Fatal(row.Status, row.Error)
	}
	h.verifyMessage(turn, "normal", "前：你好。后：同意。")
	if ok, err := h.s.Workflows.Worker().RunOnce(ctx, turn.Run); err != nil || ok {
		t.Fatal(ok, err)
	}
	if h.count("messages") != 1 {
		t.Fatal("resume created a separate message")
	}
}

func (h *host) approve(turn domain.Turn) {
	t := h.t
	t.Helper()
	ctx := t.Context()
	var token string
	if err := h.c.Storage.PG.QueryRow(ctx, `SELECT r.access_token FROM human_input_form_recipients r JOIN human_input_forms f ON f.id=r.form_id WHERE f.workflow_run_id=$1 AND r.recipient_type='standalone_web_app'`, turn.Run).Scan(&token); err != nil {
		t.Fatal(err)
	}
	if err := h.s.Workflows.SubmitForm(ctx, turn.Principal, turn.Origin, token, "ok", obj{}); err != nil {
		t.Fatal(err)
	}
}

func TestChatflowStopAndFailure(t *testing.T) {
	h := newHost(t, `{"nodes":[{"id":"s","data":{"title":"Start","type":"start"}},{"id":"c","data":{"type":"code","code_language":"python3","code":"pass","outputs":{"value":{"type":"string"}}}},{"id":"z","data":{"type":"answer","answer":"{{#c.value#}}"}}],"edges":[{"source":"s","target":"c"},{"source":"c","target":"z"}]}`)
	h.req.Inputs = obj{}
	ctx := t.Context()
	for _, stop := range []bool{true, false} {
		turn, err := h.s.Chatflow(ctx, h.req)
		if err != nil {
			t.Fatal(err)
		}
		if stop {
			if err = h.s.Workflows.Runs.Stop(ctx, turn.Principal, turn.Task); err != nil {
				t.Fatal(err)
			}
			if row := h.run(turn); row.Status != "stopped" {
				t.Fatal(row.Status, row.Error)
			}
			h.verifyMessage(turn, "normal", "")
		} else {
			row := h.run(turn)
			if row.Status != "failed" || row.Error == "" {
				t.Fatal(row.Status, row.Error)
			}
			h.verifyMessage(turn, "error", "")
			var failure string
			if err := h.c.Storage.PG.QueryRow(ctx, "SELECT error FROM messages WHERE id=$1", turn.Message).Scan(&failure); err != nil || failure != "Run failed: "+row.Error {
				t.Fatal(err, failure)
			}
		}
	}
}

func (h *host) begin(turn domain.Turn) error {
	ctx, r := h.t.Context(), turn.Caller
	return pgx.BeginFunc(ctx, h.c.Storage.PG, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockChatApp(ctx, sqlc.LockChatAppParams{Tenant: r.Tenant, App: r.App, ActorRole: r.Role, Actor: r.User, Mode: r.Mode}); err != nil {
			return err
		}
		return repo.Begin(ctx, q, &turn)
	})
}
