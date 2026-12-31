package acceptance_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const graphLLM = `{"nodes":[
 {"id":"start","data":{"type":"start","variables":[]}},
 {"id":"model","data":{"type":"llm","model":{"name":"test-chat","provider":"langgenius/demo/demo","mode":"chat","completion_params":{}},"prompt_template":[{"role":"system","text":"Reply with hello world."}]}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"answer","value_type":"string","value_selector":["model","text"]}]}}
],"edges":[{"source":"start","target":"model"},{"source":"model","target":"end"}]}`

const current = "workspaces/current/"

func (d *deployment) publish(graph string) (string, string) {
	d.T.Helper()
	app := d.JSON("POST", "apps", object{"name": "Journey", "mode": "workflow"}, 201)["id"].(string)
	path := "apps/" + app
	draft := object{"graph": json.RawMessage(graph), "features": object{}}
	d.JSON("POST", path+"/workflows/draft", draft, 200)
	d.JSON("POST", path+"/workflows/publish", object{}, 200)
	token := d.JSON("POST", path+"/api-keys", object{}, 201)["token"].(string)
	if !strings.HasPrefix(token, "app-") {
		d.T.Fatal("invalid app key")
	}
	return app, token
}

func (d *deployment) stream(key, method, path string, payload any) []object {
	d.T.Helper()
	raw, h := d.service(key, method, path, payload, 200)
	return d.events(raw, h)
}

func (d *deployment) events(raw []byte, h http.Header) []object {
	d.T.Helper()
	if !strings.HasPrefix(h.Get("Content-Type"), "text/event-stream") || h.Get("Cache-Control") != "no-cache" || h.Get("X-Accel-Buffering") != "no" {
		d.T.Fatal("invalid stream headers")
	}
	reader := sse.NewReader(bytes.NewReader(raw), 1<<20)
	var events []object
	for {
		frame, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		var event object
		if err != nil || json.Unmarshal(frame.Data, &event) != nil {
			d.T.Fatal("invalid stream", err)
		}
		events = append(events, event)
	}
	if len(events) == 0 {
		d.T.Fatal("empty stream")
	}
	return events
}

func (d *deployment) runApp(key string) string {
	d.T.Helper()
	frames := d.stream(key, "POST", "/v1/workflows/run", object{"inputs": object{}, "response_mode": "streaming", "user": "journey"})
	run, _ := frames[0]["workflow_run_id"].(string)
	var chunks []string
	finished, nodes := 0, 0
	for _, e := range frames {
		switch e["event"] {
		case "text_chunk":
			chunks = append(chunks, e["data"].(object)["text"].(string))
		case "node_finished":
			nodes++
		case "workflow_finished":
			finished++
		}
	}
	last := frames[len(frames)-1]
	if uuid.Validate(run) != nil || frames[0]["event"] != "workflow_started" || finished != 1 || nodes != 3 || last["event"] != "workflow_finished" || strings.Join(chunks, "") != "hello world" {
		d.T.Fatalf("unexpected workflow stream: %v", frames)
	}
	data := last["data"].(object)
	if data["status"] != "succeeded" || data["outputs"].(object)["answer"] != "hello world" || data["total_tokens"] != float64(7) {
		d.T.Fatal("incorrect output or tokens", data)
	}
	return run
}

func (d *deployment) history(app, run, key string, count int) {
	d.T.Helper()
	detail := d.json(key, "GET", "/v1/workflows/run/"+run, nil, 200)
	if detail["status"] != "succeeded" || detail["outputs"].(object)["answer"] != "hello world" {
		d.T.Fatal(detail)
	}
	for _, logs := range []object{
		d.json(key, "GET", "/v1/workflows/logs", nil, 200),
		d.JSON("GET", "apps/"+app+"/workflow-app-logs", nil, 200),
	} {
		if logs["total"] != float64(count) {
			d.T.Fatal("history count", logs)
		}
		found := false
		for _, item := range logs["data"].([]any) {
			row := item.(object)
			result := row["workflow_run"].(object)
			if result["id"] == run && result["total_tokens"] == float64(7) && row["created_from"] == "service-api" {
				found = true
			}
		}
		if !found {
			d.T.Fatal("run missing from history", logs)
		}
	}
}

// quotaServer speaks the external SaaS HTTP protocol. The published app uses
// a workspace credential, so only the workflow admission should be billed.
type quotaServer struct {
	mu                    sync.Mutex
	reservations, commits []object
}

func (q *quotaServer) endpoint(t *testing.T, tenant string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Billing-Api-Secret-Key") != "test-billing" {
			t.Error("billing authentication")
			http.Error(w, "key", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/account/in-freeze":
			_, _ = fmt.Fprint(w, `{"data":false,"freezeType":""}`)
		case "/v1/subscription/plan/batch":
			_ = json.NewEncoder(w).Encode(object{"data": object{tenant: object{"plan": "team"}}})
		case "/v1/quota/reserve", "/v1/quota/commit":
			var b object
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&b) != nil || b["tenant_id"] != tenant || b["feature_key"] != "api_rate_limit" {
				t.Error("billing scope", b)
				http.Error(w, "scope", 400)
				return
			}
			q.mu.Lock()
			defer q.mu.Unlock()
			if r.URL.Path == "/v1/quota/reserve" {
				q.reservations = append(q.reservations, b)
				_, _ = fmt.Fprint(w, `{"reservation_id":"one-workflow","available":9,"reserved":1}`)
			} else {
				q.commits = append(q.commits, b)
				_, _ = fmt.Fprint(w, `{"available":9,"reserved":0,"refunded":0}`)
			}
		default:
			t.Error("unexpected commercial request", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}
func (q *quotaServer) assertOne(t *testing.T, run string) {
	t.Helper()
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.reservations) != 1 || len(q.commits) != 1 || q.reservations[0]["request_id"] != run || q.reservations[0]["amount"] != float64(1) || q.commits[0]["reservation_id"] != "one-workflow" || q.commits[0]["actual_amount"] != float64(1) {
		t.Fatal("unexpected quota settlement", q.reservations, q.commits)
	}
}

func TestPublishedAppJourney(t *testing.T) {
	const secret = "custom-provider-test-key"
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path == "dispatch/llm/invoke" {
			data, _ := call.Body["data"].(object)
			credentials, _ := data["credentials"].(object)
			if credentials["api_key"] != secret || call.Identifier != mock.Identifier {
				t.Error("wrong model or credentials")
			}
		}
		if !mock.Model(w, call) {
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	pg := pgtest.Open(t)
	d := isolated(t, pg, daemon)
	stop := d.start("api")
	d.Login()
	d.JSON("POST", "workspaces/switch", object{"tenant_id": d.Tenant}, 200)
	d.JSON("POST", current+"model-providers/"+mock.Provider+"/credentials", object{"credentials": object{"api_key": secret}}, 201)
	d.JSON("POST", current+"default-model", object{"model_settings": []object{{"provider": mock.Provider, "model": "test-chat", "model_type": "llm"}}}, 200)
	app, key := d.publish(graphLLM)
	run := d.runApp(key)
	d.history(app, run, key, 1)
	other := uuid.NewString()
	pgtest.Exec(t, pg, "INSERT INTO tenants(id,name) VALUES($1,'Other')", other)
	pgtest.Exec(t, pg, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", other, d.Account)
	d.JSON("POST", "workspaces/switch", object{"tenant_id": other}, 200)
	d.JSON("GET", "apps/"+app+"/api-keys", nil, 404)
	d.JSON("GET", "apps/"+app+"/workflow-app-logs", nil, 404)
	_, otherKey := d.publish(graphLLM)
	d.json(otherKey, "GET", "/v1/workflows/run/"+run, nil, 404)
	d.JSON("POST", "workspaces/switch", object{"tenant_id": d.Tenant}, 200)
	stop()

	billing := new(quotaServer)
	d.env = append(d.env, "DEPLOYMENT_EDITION=CLOUD", "BILLING_API_URL="+billing.endpoint(t, d.Tenant), "BILLING_API_SECRET_KEY=test-billing")
	stop = d.start("api")
	// A Console JWT issued for Community is not a Cloud session. The existing
	// application key and tenant-encrypted model credentials remain valid.
	d.JSON("GET", "account/profile", nil, 401)
	d.SignIn()
	again := d.runApp(key)
	if run == again {
		t.Fatal("reused run id")
	}
	d.history(app, again, key, 2)
	replay := d.stream(key, "GET", "/v1/workflow/"+again+"/events?user=journey", nil)
	if replay[len(replay)-1]["event"] != "workflow_finished" {
		t.Fatal("missing terminal frame after reconnect")
	}
	d.json(key, "GET", "/v1/workflow/"+again+"/events?user=stranger", nil, 404)
	stop()
	billing.assertOne(t, again)
	calls := 0
	for _, c := range daemon.Calls() {
		if c.Path == "dispatch/llm/invoke" {
			calls++
			if c.Tenant != d.Tenant {
				t.Error("cross-tenant dispatch")
			}
		}
	}
	if calls != 2 {
		t.Fatal("unexpected extra invocation", calls)
	}
}
