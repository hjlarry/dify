package acceptance_test

import (
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPluginUpgradeCommand(t *testing.T) {
	db := pgtest.Open(t)
	const a = "11111111-0000-4000-8000-000000000001"
	const b = "22222222-0000-4000-8000-000000000002"
	const c = "33333333-0000-4000-8000-000000000003"
	const command = "backfill-plugin-auto-upgrade"
	var ready atomic.Bool
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Tenant != b || call.Path != "management/list" || call.Method != "GET" || call.Query.Get("page_size") != "256" || call.Query.Get("response_type") != "paged" {
			t.Error("unexpected catalog request", call.Path, call.Tenant)
			http.Error(w, "unexpected", 400)
			return
		}
		if !ready.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		var list []object
		for _, id := range []string{"model", "tool"} {
			list = append(list, object{"tenant_id": b, "plugin_id": "org/" + id, "plugin_unique_identifier": "org/" + id + ":1.0@abc", "source": "marketplace", "version": "1.0", "declaration": object{id: object{"name": id}}})
		}
		mock.Reply(w, object{"list": list, "total": len(list)})
	})
	d := isolated(t, db, daemon)
	pgtest.Exec(t, db, `INSERT INTO tenant_plugin_auto_upgrade_strategies(tenant_id,upgrade_time_of_day,exclude_plugins,include_plugins) VALUES
 ($1,0,'[]','[]'),($2,100,'["org/tool","gone","org/model"]','["org/model"]'),($3,678,'[]','[]')`, a, b, c)
	check := func(tenant string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM tenant_plugin_auto_upgrade_strategies WHERE tenant_id=$1", tenant).Scan(&n); err != nil || n != want {
			t.Fatal(tenant, n, err)
		}
	}
	d.operatorCommand(false, "", command, "--tenant-id", "bad")
	d.operatorCommand(false, "", command, "--limit", "-2")
	if out := d.run("worker", command, "--dry-run"); !strings.Contains(out, `"candidates":3`) || len(daemon.Calls()) != 0 {
		t.Fatal(out)
	}
	check(a, 1)
	check(b, 1)
	if out := d.run("worker", command, "--limit", "1"); !strings.Contains(out, `"created_rows":5`) || len(daemon.Calls()) != 0 {
		t.Fatal(out)
	}
	check(a, 6)
	check(b, 1)
	out := d.operatorCommand(false, "", command, "--tenant-id", b, "--tenant-id", c, "--limit", "0", "--batch-size", "1")
	if !strings.Contains(out, `"failed":1`) || !strings.Contains(out, `"backfilled":1`) || strings.Count(out, "backfill progress") != 2 {
		t.Fatal(out)
	}
	check(b, 1)
	check(c, 6)
	ready.Store(true)
	if out = d.run("worker", command); !strings.Contains(out, `"normalized":1`) || !strings.Contains(out, `"plugin":"gone"`) {
		t.Fatal(out)
	}
	check(b, 6)
	var correct bool
	if err := db.QueryRow(t.Context(), `SELECT bool_and(upgrade_time_of_day=100 AND strategy_setting='fix_only'
 AND include_plugins::jsonb=CASE category WHEN 'model' THEN '["org/model"]'::jsonb ELSE '[]'::jsonb END
 AND exclude_plugins::jsonb=CASE category WHEN 'model' THEN '["org/model"]'::jsonb WHEN 'tool' THEN '["org/tool"]'::jsonb ELSE '[]'::jsonb END)
 FROM tenant_plugin_auto_upgrade_strategies WHERE tenant_id=$1`, b).Scan(&correct); err != nil || !correct {
		t.Fatal(correct, err)
	}
	if out = d.run("worker", command); !strings.Contains(out, `"candidates":0`) || len(daemon.Calls()) != 2 {
		t.Fatal(out)
	}
}
