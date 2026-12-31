package acceptance_test

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestPluginUpgradeRestart(t *testing.T) {
	const old = "org/demo:2.0.1@0123456789abcdef0123456789abcdef"
	const next = "org/demo:2.0.2@0123456789abcdef0123456789abcdef"
	var lists, upgrades atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/list":
			if lists.Add(1) == 1 {
				select {
				case <-r.Context().Done():
				case <-time.After(12 * time.Second):
					t.Error("shutdown failed to cancel plugin list")
				}
				return
			}
			mock.Reply(w, object{"list": []object{{"plugin_id": "org/demo", "plugin_unique_identifier": old, "tenant_id": c.Tenant, "version": "2.0.1", "source": "marketplace", "declaration": object{"model": object{"provider": "demo"}}}}, "total": 1, "has_more": false})
		case "management/fetch/manifest":
			mock.Reply(w, object{"name": "demo"})
		case "management/decode/from_identifier":
			mock.Reply(w, object{"unique_identifier": next, "manifest": object{"name": "demo"}, "verification": object{"authorized_category": "langgenius"}})
		case "management/install/upgrade":
			if c.Body["original_plugin_unique_identifier"] != old || c.Body["new_plugin_unique_identifier"] != next {
				t.Error(c.Body)
			}
			upgrades.Add(1)
			mock.Reply(w, object{"all_installed": true, "task_id": ""})
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	pg := pgtest.Open(t)
	d := isolated(t, pg, daemon)
	d.env = append(d.env, "MARKETPLACE_ENABLED=true", "MARKETPLACE_API_URL="+daemon.URL)
	d.start("api")
	d.Login()
	const path = current + "plugin/auto-upgrade/change"
	d.JSON("POST", path, object{"category": "model", "auto_upgrade": object{"strategy_setting": "fix_only", "upgrade_time_of_day": 3600, "upgrade_mode": "partial", "include_plugins": []string{"org/demo"}}}, 200)
	// Start immediately after the producer's snapshot and reservation. The
	// global Marketplace and batch fallback are covered by TestScheduledPluginUpgrades.
	if err := d.cache.Set("plugin_autoupgrade_check_task:cached_plugin_snapshot:org/demo", `{"org":"org","name":"demo","latest_version":"2.0.2","latest_package_identifier":"`+next+`","latest_package_url":"https://example.invalid/package","plugin_id":"org/demo"}`); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, pg, `INSERT INTO go_plugin_upgrades(tenant_id,category,logical_day,settings,deadline,available_at)
        SELECT tenant_id,category,current_date,to_jsonb(s),now()+interval '3 hours',now()
        FROM tenant_plugin_auto_upgrade_strategies s WHERE tenant_id=$1 AND category='model' AND upgrade_time_of_day=3600`, d.Tenant)
	pgtest.Exec(t, pg, "UPDATE tenant_plugin_auto_upgrade_strategies SET strategy_setting='disabled' WHERE tenant_id=$1", d.Tenant)
	stop := d.start("worker")
	d.await("running plugin check", func() bool { return lists.Load() == 1 })
	stop()
	if upgrades.Load() != 0 {
		t.Fatal("upgrade during interrupted check")
	}
	n, err := pg.Exec(t.Context(), "UPDATE go_plugin_upgrades SET available_at=now() WHERE lease IS NOT NULL AND available_at>now() AND tenant_id=$1", d.Tenant)
	if err != nil || n.RowsAffected() != 1 {
		t.Fatal("lost reservation", n, err)
	}
	d.start("worker")
	d.start("worker")
	d.await("settled upgrade", func() bool {
		var done bool
		return pg.QueryRow(t.Context(), "SELECT lease IS NULL AND available_at IS NULL FROM go_plugin_upgrades WHERE tenant_id=$1", d.Tenant).Scan(&done) == nil && done
	})
	if lists.Load() != 2 || upgrades.Load() != 1 {
		t.Fatal(lists.Load(), upgrades.Load())
	}
}
