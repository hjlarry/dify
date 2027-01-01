package transport_test

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/redis/go-redis/v9"
)

const enginePath = "/console/api/workspaces/current/engine-preference"
const enginePrefix = "isolated:engine_route:"

func dualFixture(t *testing.T) (*consoleFixture, cookies, domain.ConsoleSubject) {
	f := fixture(t)
	jar := f.setup()
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	actor := domain.ConsoleSubject{AccountID: who["account"].(string), Workspace: domain.Workspace{ID: who["tenant"].(string), Role: "owner"}}
	rdb := redis.NewClient(&redis.Options{Addr: f.redis.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	f.auth.Engines = repo.NewEngineStore(f.db, rdb, f.auth.Config.RedisPrefix)
	f.auth.Config.EngineRouteKey = "local-gateway"
	f.mux = http.NewServeMux()
	transport.Console{Auth: f.auth}.Register(f.mux)
	return f, jar, actor
}

func choiceBody(tenant, engine string) string {
	return fmt.Sprintf(`{"workspace_id":%q,"engine":%q}`, tenant, engine)
}

func seedApproval(t *testing.T, f *consoleFixture, tenant string) string {
	t.Helper()
	run, workflow, app, pause := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
 VALUES($1,$2,$3,$4,'workflow','app-run','1','paused','account',gen_random_uuid())`, run, tenant, app, workflow)
	pgtest.Exec(t, f.db, `INSERT INTO workflow_pauses(id,workflow_id,workflow_run_id,state_object_key) VALUES($1,$2,$3,'snapshot')`, pause, workflow, run)
	for _, node := range []string{"a", "b"} {
		form := uuid.NewString()
		pgtest.Exec(t, f.db, `INSERT INTO human_input_forms(id,tenant_id,app_id,workflow_run_id,form_kind,node_id,form_definition,rendered_content,status,expiration_time)
 VALUES($1,$2,$3,$4,'runtime',$5,'{}','approval','waiting',now()+interval '1 day')`, form, tenant, app, run, node)
		pgtest.Exec(t, f.db, `INSERT INTO workflow_pause_reasons(id,pause_id,type_,form_id,node_id,message)
 VALUES(gen_random_uuid(),$1,'hitl_required',$2,$3,'pending')`, pause, form, node)
	}
	return run
}

// spec: workspace-engine-selection/a-manager-switches-with-pending-approvals
func TestWorkspaceEngineChoice(t *testing.T) {
	f, jar, actor := dualFixture(t)
	get := func() map[string]any { return payload(f.expect("GET", enginePath, "", jar, 200)) }
	if d := get(); d["engine"] != "python" || d["source"] != "default" || d["workspace_id"] != actor.ID {
		t.Fatal(d)
	}
	run := seedApproval(t, f, actor.ID)
	seedApproval(t, f, uuid.NewString())
	if d := get(); d["pending_approvals"] != float64(1) {
		t.Fatal(d)
	}
	set := choiceBody(actor.ID, "go")
	if d := payload(f.expect("PUT", enginePath, set, jar, 200)); d["preference"] != "go" || d["engine"] != "go" || d["source"] != "preference" {
		t.Fatal(d)
	}
	pgtest.Exec(t, f.db, "UPDATE human_input_forms SET status='submitted' WHERE workflow_run_id=$1", run)
	if d := get(); d["pending_approvals"] != float64(0) {
		t.Fatal(d)
	}
}

// spec: workspace-engine-selection/restore-a-saved-choice-after-an-override
func TestWorkspaceEngineRollout(t *testing.T) {
	f, jar, actor := dualFixture(t)
	key := enginePrefix + "tenant:" + actor.ID
	setting := func(k, v string) {
		t.Helper()
		if err := f.redis.Set(enginePrefix+k, v); err != nil {
			t.Fatal(err)
		}
	}
	check := func(engine, source string) {
		t.Helper()
		d := payload(f.expect("GET", enginePath, "", jar, 200))
		if d["engine"] != engine || d["source"] != source {
			t.Fatal(d)
		}
	}
	setting("rollout_percent", "100")
	check("go", "rollout")
	f.expect("PUT", enginePath, choiceBody(actor.ID, "python"), jar, 200)
	check("python", "preference")
	f.expect("PUT", enginePath, choiceBody(actor.ID, "go"), jar, 200)
	setting("kill_switch", "python")
	check("python", "override")
	f.redis.Del(enginePrefix + "kill_switch")
	check("go", "preference")
	f.redis.FlushAll()
	check("go", "preference")
	if v, err := f.redis.Get(key); err != nil || v != "go" || f.redis.TTL(key) != 10*time.Minute {
		t.Fatal(v, err, f.redis.TTL(key))
	}
	f.redis.FastForward(11 * time.Minute)
	check("go", "preference")
}

// spec: workspace-engine-selection/a-member-cannot-change-the-choice
func TestWorkspaceEnginePermissions(t *testing.T) {
	f, jar, actor := dualFixture(t)
	good := choiceBody(actor.ID, "go")
	f.expect("GET", enginePath, "", nil, 401)
	if got := f.send("PUT", enginePath, good, jar, false).Code; got != 401 {
		t.Fatal(got)
	}
	f.expect("PUT", enginePath, choiceBody(actor.ID, "unknown"), jar, 400)
	f.expect("PUT", enginePath, choiceBody(uuid.NewString(), "go"), jar, 409)
	f.expect("PUT", enginePath, `{"engine":"go"}`, jar, 422)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", actor.AccountID)
	f.expect("PUT", enginePath, good, jar, 403)
	f.expect("GET", enginePath, "", jar, 403)
	if err := f.auth.Engines.Choose(t.Context(), actor, "go"); err != domain.ErrEngineManager {
		t.Fatalf("stale membership: %v", err)
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='admin' WHERE account_id=$1", actor.AccountID)
	if d := payload(f.expect("GET", enginePath, "", jar, 200)); d["preference"] != "" {
		t.Fatal(d)
	}
	f.expect("PUT", enginePath, good, jar, 200)
}

func TestWorkspaceEngineConcurrentWriters(t *testing.T) {
	f, _, actor := dualFixture(t)
	ctx := t.Context()
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if err := f.auth.Engines.Choose(ctx, actor, []string{"go", "python"}[i%2]); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var engine, account string
	if err := f.db.QueryRow(ctx, "SELECT engine,updated_by::text FROM go_tenant_engine_preferences WHERE tenant_id=$1", actor.ID).Scan(&engine, &account); err != nil {
		t.Fatal(err)
	}
	if v, err := f.redis.Get(enginePrefix + "tenant:" + actor.ID); err != nil || engine != v || account != actor.AccountID {
		t.Fatal(v, err, engine, account)
	}
}

func TestWorkspaceEngineMultipleReplicas(t *testing.T) {
	f, _, actor := dualFixture(t)
	ctx := t.Context()
	cache := redis.NewClient(&redis.Options{Addr: f.redis.Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	other := repo.NewEngineStore(f.db, cache, f.auth.Config.RedisPrefix)
	check := func(want string) {
		t.Helper()
		rules, err := other.Rules(ctx, actor.ID)
		if err != nil || rules.Preference != want {
			t.Fatalf("second replica wanted %q: %+v, %v", want, rules, err)
		}
	}
	check("")
	check("")
	if err := f.auth.Engines.Choose(ctx, actor, "go"); err != nil {
		t.Fatal(err)
	}
	f.redis.FlushAll()
	check("go")
	check("go")
	if err := f.auth.Engines.Choose(ctx, actor, "python"); err != nil {
		t.Fatal(err)
	}
	check("python")
}
