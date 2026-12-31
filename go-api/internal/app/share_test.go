package app_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/apptest"
	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/conversation/conversationtest"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

type obj = map[string]any

type shared struct {
	*consoletest.Console
	svc                   *apps.Service
	w                     *workflow.Service
	guest                 *http.Client
	app, code, key, token string
}

func shareHost(t *testing.T, graph string) *shared {
	t.Helper()
	return shareHostWithDaemon(t, graph, "http://127.0.0.1:1", "testing")
}

func shareHostWithDaemon(t *testing.T, graph, base, key string) *shared {
	t.Helper()
	c, w := workflowtest.Host(t, base, key)
	console, tokens := identity.Register(nil, c.Auth.Config, c.Storage, c.Auth.SaaS, c.Auth.Enterprise)
	chats, launch, svc := apptest.Register(c, w, tokens.Store)
	workflowtest.RegisterHTTP(c, w, launch, svc, tokens)
	conversationtest.RegisterWeb(c, chats, launch)
	knowledge.RegisterAppFiles(c.Mux, w.Knowledge.Files, tokens, console.WebRequired, w)
	h := &shared{Console: c, svc: svc, w: w, guest: &http.Client{Timeout: 15 * time.Second}, key: "app-" + uuid.NewString(), code: "shared"}
	h.app = workflowtest.Request(t, c, graph).Target.App
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO sites(app_id,title,code,default_language,customize_token_strategy,custom_disclaimer) VALUES($1,'Site',$2,'zh-Hans','not_allow','notice')`, h.app, h.code)
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO api_tokens(tenant_id,app_id,token,type) VALUES($1,$2,$3,'app')", h.Tenant, h.app, h.key)
	h.token = h.web("GET", "passport?user_id=guest", nil, 200)["access_token"].(string)
	return h
}

func (h *shared) request(method, path, media string, data io.Reader, service bool, status int) ([]byte, http.Header) {
	h.T.Helper()
	req, err := http.NewRequestWithContext(h.T.Context(), method, h.URL+path, data)
	if err != nil {
		h.T.Fatal(err)
	}
	if service {
		req.Header.Set("Authorization", "Bearer "+h.key)
	} else {
		req.Header.Set("X-App-Code", h.code)
		if h.token != "" {
			req.Header.Set("X-App-Passport", h.token)
		}
	}
	if media != "" {
		req.Header.Set("Content-Type", media)
	}
	resp, err := h.guest.Do(req)
	if err != nil {
		h.T.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status {
		h.T.Fatalf("%s %s: %d, want %d, %.1000s %v", method, path, resp.StatusCode, status, raw, err)
	}
	return raw, resp.Header
}
func (h *shared) web(method, path string, body any, status int) obj {
	h.T.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		h.T.Fatal(err)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(raw)
	}
	b, _ := h.request(method, "/api/"+path, "application/json", reader, false, status)
	if status == 204 {
		return nil
	}
	var out obj
	if err = json.Unmarshal(b, &out); err != nil {
		h.T.Fatalf("%s: %.512s %v", path, b, err)
	}
	return out
}

func (h *shared) stream(method, path string, body any) []obj {
	h.T.Helper()
	var data io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			h.T.Fatal(err)
		}
		data = bytes.NewReader(raw)
	}
	raw, headers := h.request(method, "/api/"+path, "application/json", data, false, 200)
	if headers.Get("Content-Type") != "text/event-stream; charset=utf-8" || headers.Get("Cache-Control") != "no-cache" || headers.Get("X-Accel-Buffering") != "no" {
		h.T.Fatalf("SSE %s headers %v %.300s", path, headers, raw)
	}
	frames := []obj{}
	reader := sse.NewReader(bytes.NewReader(raw), 1<<20)
	for {
		f, err := reader.Next()
		if err == io.EOF {
			break
		}
		var item obj
		if err != nil || json.Unmarshal(f.Data, &item) != nil {
			h.T.Fatal(path, err, string(raw))
		}
		checkPublic(h.T, item)
		frames = append(frames, item)
	}
	if len(frames) == 0 {
		h.T.Fatal(path, string(raw))
	}
	return frames
}

func checkPublic(t testing.TB, frame obj) {
	t.Helper()
	d, _ := frame["data"].(obj)
	if _, ok := d["total_tokens"]; ok {
		t.Fatal("public token usage", frame)
	}
	if m, ok := frame["metadata"].(obj); ok && m["usage"] != nil {
		t.Fatal("public metadata usage", frame)
	}
	if frame["event"] == "node_finished" || frame["event"] == "node_started" || frame["event"] == "node_retry" {
		for _, k := range []string{"inputs", "outputs", "process_data", "execution_metadata", "error"} {
			if d[k] != nil {
				t.Fatal("private step field", k, frame)
			}
		}
		if files, _ := d["files"].([]any); len(files) != 0 {
			t.Fatal("private step files", frame)
		}
	}
}

func TestAnonymousShareAndEmbed(t *testing.T) {
	graph, inputs := workflowtest.Branch(t)
	h := shareHost(t, graph)
	if cfg := h.web("GET", "system-features", nil, 200); cfg["console_web_url"] == nil || cfg["webapp_url"] != nil {
		t.Fatal(cfg)
	}
	site := h.web("GET", "site", nil, 200)
	if site["app_id"] != h.app || site["end_user_id"] == nil {
		t.Fatal(site)
	}
	p := h.web("GET", "parameters", nil, 200)
	if len(p["user_input_form"].([]any)) != 1 || p["connection_revision"] == nil {
		t.Fatal(p)
	}
	if icons := h.web("GET", "meta", nil, 200)["tool_icons"].(obj); len(icons) > 0 {
		t.Fatal(icons)
	}

	h.web("POST", "workflows/run", obj{}, 422)
	body := obj{"inputs": inputs, "user": "other", "workflow_id": uuid.NewString(), "response_mode": "blocking", "connection_revision": p["connection_revision"]}
	frames := h.stream("POST", "workflows/run", body)
	workflowtest.CheckBranch(t, frames, false)
	run := frames[0]["workflow_run_id"].(string)
	task := frames[0]["task_id"].(string)
	var user, origin string
	if err := h.Storage.PG.QueryRow(t.Context(), `SELECT created_by::text,triggered_from FROM workflow_runs WHERE id=$1 AND app_id=$2`, run, h.app).Scan(&user, &origin); err != nil || user != site["end_user_id"] || origin != "app-run" {
		t.Fatal(err, user, origin)
	}
	endpoint := "workflow/" + run + "/events?include_state_snapshot=true"
	done := h.stream("GET", endpoint, nil)
	if len(done) != 1 || done[0]["event"] != "workflow_finished" || done[0]["data"].(obj)["outputs"].(obj)["answer"] != "only" {
		t.Fatal(done)
	}
	if result := h.web("POST", "workflows/tasks/"+task+"/stop", nil, 200); result["result"] != "success" {
		t.Fatal(result)
	}
	h.token = h.web("GET", "passport?user_id=another", nil, 200)["access_token"].(string)
	if h.web("GET", "site", nil, 200)["end_user_id"] == site["end_user_id"] {
		t.Fatal("passport shared between browsers")
	}
	h.web("GET", endpoint, nil, 404)
	h.token = ""
	h.web("POST", "workflows/run", body, 401)
}

func TestAnonymousChatflowHistory(t *testing.T) {
	graph, inputs := workflowtest.Branch(t)
	h := shareHost(t, graph)
	db := h.Storage.PG
	pgtest.Exec(t, db, "UPDATE apps SET mode='advanced-chat' WHERE id=$1", h.app)
	pgtest.Exec(t, db, "UPDATE workflows SET type='chat' WHERE app_id=$1", h.app)
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"]
	h.web("POST", "workflows/run", obj{"inputs": inputs}, 400)
	h.web("POST", "chat-messages", obj{"inputs": inputs}, 422)
	body := obj{"inputs": inputs, "query": "Hello", "user": "attacker", "response_mode": "streaming", "workflow_id": "ignored", "auto_generate_name": true, "connection_revision": rev}
	frames := h.stream("POST", "chat-messages", body)
	workflowtest.CheckBranch(t, frames, true)
	last := frames[len(frames)-1]
	id, mid, task := last["conversation_id"].(string), last["message_id"].(string), last["task_id"].(string)
	for _, f := range frames {
		if f["conversation_id"] != id || f["message_id"] != mid {
			t.Fatal(f)
		}
	}
	h.web("POST", "chat-messages/"+task+"/stop", nil, 200)
	body["response_mode"], body["conversation_id"], body["query"] = "blocking", id, "Again"
	next := h.web("POST", "chat-messages", body, 200)
	checkPublic(t, next)
	if next["answer"] != "only" || next["conversation_id"] != id || next["message_id"] == mid {
		t.Fatal(next)
	}
	path := "conversations/" + id
	rename := h.web("POST", path+"/name", obj{"name": "My chat"}, 200)
	if rename["id"] != id || rename["name"] != "My chat" {
		t.Fatal(rename)
	}
	if p := h.web("GET", "conversations?limit=1", nil, 200); p["has_more"] != false || p["data"].([]any)[0].(obj)["name"] != "My chat" {
		t.Fatal(p)
	}
	fb := "messages/" + mid + "/feedbacks"
	h.web("POST", fb, obj{"rating": "like"}, 200)
	msgs := "messages?conversation_id=" + id
	page := h.web("GET", msgs, nil, 200)
	data := page["data"].([]any)
	if len(data) != 2 || data[0].(obj)["feedback"].(obj)["rating"] != "like" || data[1].(obj)["answer"] != "only" {
		t.Fatal(page)
	}
	guest := h.token
	h.token = h.web("GET", "passport?user_id=someone-else", nil, 200)["access_token"].(string)
	if p := h.web("GET", "conversations", nil, 200); len(p["data"].([]any)) != 0 {
		t.Fatal(p)
	}
	h.web("GET", msgs, nil, 404)
	h.web("POST", fb, obj{"rating": "dislike"}, 404)
	h.web("POST", "chat-messages", body, 404)
	h.web("DELETE", path, nil, 404)
	h.token = guest
	h.web("DELETE", path, nil, 204)
	h.web("GET", msgs, nil, 404)
}
