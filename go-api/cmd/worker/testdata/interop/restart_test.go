// Run with go test -count=1 -v ./cmd/worker/testdata/interop.
// Requires PostgreSQL tools and redis-server. All storage is disposable.
package interop

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func start(t *testing.T, dir string, env []string, program string, args ...string) func() {
	t.Helper()
	p := exec.Command(program, args...)
	p.Dir, p.Env, p.Stderr = dir, env, os.Stderr
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	stop := sync.OnceFunc(func() {
		_ = p.Process.Signal(syscall.SIGTERM)
		select {
		case e := <-done:
			if e != nil {
				t.Error(program, e)
			}
		case <-time.After(10 * time.Second):
			_ = p.Process.Kill()
			<-done
			t.Error(program, "shutdown timed out")
		}
	})
	t.Cleanup(stop)
	return stop
}

func await(t *testing.T, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatal("condition not met", ctx.Err())
		case <-time.After(30 * time.Millisecond):
		}
	}
}

func TestTwoProcesses(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "dify-worker-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	build := exec.CommandContext(t.Context(), "go", "build", "-o", dir+"/", "./cmd/api", "./cmd/worker")
	build.Dir = "../../../.."
	if out, e := build.CombinedOutput(); e != nil {
		t.Fatal(string(out), e)
	}
	pg := pgtest.Open(t)
	socket := filepath.Join(dir, "redis.sock")
	start(t, dir, []string{}, "redis-server", "--port", "0", "--unixsocket", socket, "--dir", dir, "--save", "", "--appendonly", "no")
	rc := redis.NewClient(&redis.Options{Network: "unix", Addr: socket})
	defer rc.Close()
	await(t, func() bool { return rc.Ping(t.Context()).Err() == nil })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	env := []string{"GO_API_ADDR=" + addr, "SECRET_KEY=" + uuid.NewString(), "DATABASE_URL=" + pg.Config().ConnString(), "REDIS_URL=unix://" + socket + "?db=0", "STORAGE_LOCAL_PATH=" + dir + "/storage", "KEYWORD_DATA_SOURCE_TYPE=file", "CELERY_WORKER_CONCURRENCY=2"}
	daemon := callbackDaemon(t)
	env = append(env, "PLUGIN_DAEMON_URL="+daemon.URL, "PLUGIN_DAEMON_KEY="+mock.Key)
	api := filepath.Join(dir, "api")
	worker := filepath.Join(dir, "worker")
	c := &consoletest.Console{T: t, URL: "http://" + addr, Storage: &db.Connections{PG: pg}}
	open := func() func() {
		stop := start(t, dir, env, api)
		jar, _ := cookiejar.New(nil)
		c.Client = &http.Client{Jar: jar, Timeout: 5 * time.Second}
		await(t, func() bool {
			r, e := c.Client.Get(c.URL + "/health")
			if e != nil {
				return false
			}
			r.Body.Close()
			return r.StatusCode == 200
		})
		return stop
	}
	stop := open()
	c.Login()
	cfg := config.Config{DatabaseURL: pg.Config().ConnString(), RedisURL: "unix://" + socket + "?db=0", SecretKey: strings.TrimPrefix(env[1], "SECRET_KEY="), Edition: "COMMUNITY", PluginDaemonURL: "http://127.0.0.1:5002", PluginDaemonTimeout: time.Second}
	cfg.StoragePath = dir + "/storage"
	host, err := backend.Open(t.Context(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	app, revision := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, pg, "INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'workflow','workflow',true,true)", app, c.Tenant)
	graph := `{"nodes":[{"id":"s","data":{"type":"start","variables":[{"type":"text-input","variable":"word"}]}},{"id":"e","data":{"type":"end","outputs":[{"variable":"answer","value_selector":["s","word"]}]}}],"edges":[{"source":"s","target":"e"}]}`
	pgtest.Exec(t, pg, "INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES ($1,$2,$3,$4,'workflow','draft',$5,'{}',now())", revision, c.Tenant, app, c.Account, graph)
	target := domain.Target{Principal: domain.Principal{Tenant: c.Tenant, App: app, Role: "account", User: c.Account}, Draft: true}
	type object = map[string]any
	ds := c.JSON("POST", "datasets", object{"name": "local", "indexing_technique": "economy"}, 201)["id"].(string)
	key := c.JSON("POST", "datasets/api-keys", object{}, 200)["token"].(string)
	post := func(path, body string) string {
		t.Helper()
		req, e := http.NewRequestWithContext(t.Context(), "POST", c.URL+"/v1/datasets/"+ds+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, e := c.Client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatal(path, res.StatusCode)
		}
		var result object
		if err := json.NewDecoder(res.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		if doc, ok := result["document"].(object); ok {
			return doc["id"].(string)
		}
		rows := result["records"].([]any)
		if len(rows) == 0 {
			return ""
		}
		if len(rows) != 1 {
			t.Fatal("duplicate hit")
		}
		return rows[0].(object)["segment"].(object)["content"].(string)
	}
	doc := post("/document/create-by-text", `{"name":"sample","text":"Dify database"}`)
	// The first worker disappeared while owning a lease. Recover it without
	// calling any private handler or re-enqueuing an import.
	pgtest.Exec(t, pg, `UPDATE go_knowledge_jobs SET lease=gen_random_uuid(),attempt=1,available_at=now()-interval '1 minute' WHERE document_id=$1`, doc)
	// The first process has polling disabled. Enabling it on restart must
	// dispatch a missed schedule exactly once, without an API resubmission.
	scheduled, published := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, pg, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,workflow_id) VALUES($1,$2,'Timer','workflow',false,false,$3)`, scheduled, c.Tenant, published)
	const scheduleGraph = `{"nodes":[{"id":"tick","data":{"type":"trigger-schedule","mode":"cron","cron_expression":"@yearly"}},{"id":"e","data":{"type":"end","outputs":[{"variable":"owner","value_selector":["sys","user_id"]}]}}],"edges":[{"source":"tick","target":"e"}]}`
	pgtest.Exec(t, pg, `INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES ($1,$2,$3,$4,'workflow','published',$5,'{}',now())`, published, c.Tenant, scheduled, c.Account, scheduleGraph)
	pgtest.Exec(t, pg, `INSERT INTO app_triggers(tenant_id,app_id,node_id,trigger_type,title,status,updated_at) VALUES ($1,$2,'tick','trigger-schedule','timer','enabled',now())`, c.Tenant, scheduled)
	pgtest.Exec(t, pg, `INSERT INTO workflow_schedule_plans(tenant_id,app_id,node_id,cron_expression,timezone,next_run_at) VALUES ($1,$2,'tick','@yearly','UTC',now()-interval '1 day')`, c.Tenant, scheduled)
	check := submitCallbacks(t, c, daemon)
	// Acknowledge callbacks while no worker is running, then discard all API memory.
	stop()
	stop = open()
	for i, word := range []string{"database", "workflow"} {
		if i > 0 {
			post("/documents/"+doc+"/update-by-text", `{"name":"sample","text":"Dify workflow"}`)
		}
		invocation, err := host.Workflows.Submit(t.Context(), workflow.Request{Target: target, Origin: "debugger", Inputs: object{"word": word}})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, ok, err := host.Workflows.Runs.Claim(t.Context(), invocation.Owner.Run, time.Minute); !ok || err != nil {
				t.Fatal(ok, err)
			}
			pgtest.Exec(t, pg, "UPDATE go_workflow_jobs SET available_at=now()-interval '1 second' WHERE run_id=$1", invocation.Owner.Run)
		}
		workerEnv := append([]string{}, env...)
		if i == 0 {
			workerEnv = append(workerEnv, "ENABLE_WORKFLOW_SCHEDULE_POLLER_TASK=false")
		}
		end := start(t, dir, workerEnv, worker)
		await(t, func() bool {
			row, err := host.Workflows.Runs.Get(t.Context(), target.Principal, invocation.Owner.Run)
			if err != nil {
				t.Fatal(err)
			}
			if !row.Terminal() {
				return false
			}
			if row.Status != "succeeded" || row.Steps != 2 || string(row.Outputs) != fmt.Sprintf(`{"answer":%q}`, word) {
				t.Fatal(row.Status, row.Error, string(row.Outputs))
			}
			return true
		})
		await(t, func() bool {
			var count int
			if err := pg.QueryRow(t.Context(), `SELECT count(*) FROM go_knowledge_jobs WHERE document_id=$1 AND completed_at IS NULL`, doc).Scan(&count); err != nil {
				t.Fatal(err)
			}
			return count == 0
		})
		await(t, func() bool {
			var count, succeeded int
			if err := pg.QueryRow(t.Context(), `SELECT count(*),count(*) FILTER (WHERE status='succeeded' AND outputs::jsonb->>'owner'=$2::text) FROM workflow_trigger_logs WHERE app_id=$1`, scheduled, c.Account).Scan(&count, &succeeded); err != nil {
				t.Fatal(err)
			}
			if count > i {
				t.Fatal("unexpected schedule dispatch", i, count)
			}
			return succeeded == i
		})
		check()
		end()
		stop()
		stop = open()
		if got := post("/retrieve", fmt.Sprintf(`{"query":%q}`, word)); got != "Dify "+word {
			t.Fatal(got)
		}
	}
	if got := post("/retrieve", `{"query":"database"}`); got != "" {
		t.Fatal("obsolete keyword after restart", got)
	}
	stop()
}
