package acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const timerGraph = `{"nodes":[
 {"id":"tick","data":{"type":"trigger-schedule","title":"Annual","mode":"cron","cron_expression":"0 0 1 1 *","timezone":"UTC"}},
 {"id":"done","data":{"type":"end","outputs":[{"variable":"owner","value_selector":["sys","user_id"]}]}}
],"edges":[{"source":"tick","target":"done"}]}`

func TestLocalSandboxIsolation(t *testing.T) {
	raw, err := os.ReadFile("../../compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var stack struct {
		Services map[string]struct {
			Environment map[string]string
			Networks    []string
			Ports       []string
		}
		Networks map[string]struct{ Internal bool }
	}
	if err := yaml.Unmarshal(raw, &stack); err != nil {
		t.Fatal(err)
	}
	sandbox := stack.Services["sandbox"]
	if sandbox.Environment["ENABLE_NETWORK"] != "true" {
		t.Fatal("sandbox 0.2.15 rejects Code and Template requests when networking is disabled")
	}
	if !stack.Networks["sandbox"].Internal || !slices.Equal(sandbox.Networks, []string{"sandbox"}) || len(sandbox.Ports) > 0 {
		t.Fatal("the sandbox must stay on the private network without published ports")
	}
	for _, name := range []string{"api", "worker"} {
		if !slices.Contains(stack.Services[name].Networks, "sandbox") {
			t.Fatalf("%s cannot reach the sandbox", name)
		}
	}
}

func TestGoOnlyDeployment(t *testing.T) {
	pg := pgtest.Empty(t)
	d := isolated(t, pg, modelDaemon(t))
	for _, name := range []string{"api", "worker"} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		cmd := exec.CommandContext(ctx, filepath.Join(d.dir, name))
		cmd.Env, cmd.Dir = d.env, d.dir
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil || !bytes.Contains(out, []byte("missing 1.21.1 schema")) {
			t.Fatalf("%s failed to reject an unmigrated database: %v %s", name, err, out)
		}
	}
	d.run("migrate", "-mode", "install")
	d.run("migrate", "-mode", "check")
	d.run("worker", "-pauses", "check")
	stop := d.start("api")
	d.Do("GET", "/readyz", "", nil, 200)
	d.cache.SetError("ERR fixture unavailable")
	d.Do("GET", "/healthz", "", nil, 200)
	if data := d.Do("GET", "/readyz", "", nil, 503); bytes.Contains(data, []byte("fixture")) {
		t.Fatal("leaked dependency failure")
	}
	d.cache.SetError("")
	d.Do("GET", "/readyz", "", nil, 200)
	d.Login()
	publish := func(name string) string {
		t.Helper()
		id := d.JSON("POST", "apps", object{"name": name, "mode": "workflow"}, 201)["id"].(string)
		path := "apps/" + id
		d.JSON("POST", path+"/workflows/draft", object{"graph": json.RawMessage(timerGraph), "features": object{}}, 200)
		d.JSON("POST", path+"/workflows/publish", object{}, 200)
		bindings := d.JSON("GET", path+"/triggers", nil, 200)["data"].([]any)
		if len(bindings) != 1 || bindings[0].(object)["status"] != "enabled" || bindings[0].(object)["trigger_type"] != "trigger-schedule" {
			t.Fatal(bindings)
		}
		// Advance only the next due timestamp. The worker must create and
		// dispatch the invocation from the persisted publication by itself.
		pgtest.Exec(t, pg, `UPDATE workflow_schedule_plans SET next_run_at=now()-interval '1 hour' WHERE app_id=$1 AND tenant_id=$2`, id, d.Tenant)
		return id
	}
	completed := func(id string) bool {
		t.Helper()
		var n int
		var valid bool
		err := pg.QueryRow(t.Context(), `SELECT count(*),coalesce(bool_and(
           l.status='succeeded' AND r.status='succeeded' AND r.triggered_from='schedule'
           AND r.total_steps=2 AND r.created_by=$2 AND r.created_by_role='account'
           AND l.outputs::jsonb->>'owner'=$2::uuid::text AND p.next_run_at>now()
        ),false)
        FROM workflow_trigger_logs l JOIN workflow_runs r ON r.id=l.workflow_run_id
        JOIN workflow_schedule_plans p ON p.app_id=l.app_id
        WHERE l.app_id=$1 AND l.tenant_id=$3`, id, d.Account, d.Tenant).Scan(&n, &valid)
		if err != nil || n > 1 {
			t.Fatal("schedule delivery", n, err)
		}
		return valid && n == 1
	}
	first := publish("Before restart")
	stop()
	worker := d.start("worker")
	d.await("independent schedule dispatch", func() bool { return completed(first) })
	worker()
	d.run("migrate", "-mode", "check")
	d.run("worker", "-pauses", "import")
	d.run("worker", "-cutover", "database")
	stop = d.start("api")
	if d.JSON("GET", "account/profile", nil, 200)["id"] != d.Account {
		t.Fatal("lost owner session")
	}
	second := publish("After restart")
	stop()
	worker = d.start("worker")
	d.await("dispatch after restart", func() bool { return completed(second) })
	worker()
	if !completed(first) {
		t.Fatal("the first tick was lost on restart")
	}
	var count int
	if err := pg.QueryRow(t.Context(), "SELECT count(*) FROM workflow_runs").Scan(&count); err != nil || count != 2 {
		t.Fatal("duplicate workflow", count, err)
	}
}
