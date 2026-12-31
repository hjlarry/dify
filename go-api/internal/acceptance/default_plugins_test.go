package acceptance_test

import (
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestDefaultPluginsJourney(t *testing.T) {
	const identifier = "langgenius/demo:1.0.0@0123456789abcdef0123456789abcdef"
	task := uuid.NewString()
	var ready atomic.Bool
	var installs, polls atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/install/tasks":
			mock.Reply(w, []object{})
		case "management/fetch/manifest":
			mock.Reply(w, object{"name": "demo"})
		case "management/decode/from_identifier":
			if c.Query.Get("plugin_unique_identifier") != identifier {
				t.Error("unexpected package")
			}
			mock.Reply(w, object{"unique_identifier": identifier, "manifest": object{"name": "demo"}, "verification": object{"authorized_category": "langgenius"}})
		case "management/install/identifiers":
			installs.Add(1)
			mock.Reply(w, object{"all_installed": false, "task_id": task})
		case "management/install/tasks/" + task:
			polls.Add(1)
			status := "running"
			if ready.Load() {
				status = "success"
			}
			mock.Reply(w, object{"tenant_id": c.Tenant, "id": task, "status": status})
		default:
			if !mock.Model(w, c) {
				t.Error(c.Path)
				http.NotFound(w, r)
			}
		}
	})
	pg := pgtest.Open(t)
	d := isolated(t, pg, daemon)
	d.env = append(d.env, "MARKETPLACE_ENABLED=true", "MARKETPLACE_API_URL="+daemon.URL, "NEW_USER_DEFAULT_PLUGIN_IDS=langgenius/demo,langgenius/demo", "NEW_USER_DEFAULT_MODELS=text-embedding:acme/embedding/embed:embed:latest")
	d.start("api")
	d.Login()
	ctx := t.Context()
	query := func(sql string) int {
		t.Helper()
		var n int
		if err := pg.QueryRow(ctx, sql, d.Tenant).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if query("SELECT count(*) FROM go_plugin_defaults WHERE tenant_id=$1 AND plugin_ids=ARRAY['langgenius/demo'] AND attempt=0") != 1 || installs.Load() != 0 {
		t.Fatal("API failed to enqueue exactly one initial job")
	}
	// Start after package resolution so this process test needs no public
	// Marketplace. TestDefaultPlugins covers the catalog HTTP exchange.
	pgtest.Exec(t, pg, "UPDATE go_plugin_defaults SET identifiers=ARRAY[$2::text] WHERE tenant_id=$1", d.Tenant, identifier)
	stop := d.start("worker")
	d.await("ongoing installation", func() bool {
		return polls.Load() > 0 && query("SELECT count(*) FROM go_plugin_defaults WHERE tenant_id=$1 AND task_id IS NOT NULL AND attempt>0 AND lease IS NULL") == 1
	})
	stop()
	if query("SELECT count(*) FROM tenant_default_models WHERE tenant_id=$1") != 0 {
		t.Fatal("saved models before plugin task finished")
	}
	d.JSON("POST", current+"model-providers/"+mock.Provider+"/credentials", object{"credentials": object{"api_key": "local-only"}}, 201)
	ready.Store(true)
	d.start("worker")
	d.start("worker")
	d.await("models initialized after worker restart", func() bool { return query("SELECT count(*) FROM go_plugin_defaults WHERE tenant_id=$1") == 0 })
	if installs.Load() != 1 || polls.Load() < 2 || query("SELECT count(*) FROM tenant_default_models WHERE tenant_id=$1 AND model_name IN ('test-chat','embed:latest')") != 2 {
		t.Fatal("wrong install or model count", installs.Load(), polls.Load())
	}
	if m := d.JSON("GET", current+"default-model?model_type=llm", nil, 200)["data"].(object); m["model"] != "test-chat" {
		t.Fatal(m)
	}
}
