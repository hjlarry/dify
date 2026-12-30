package provider_test

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestAutoUpgradeSettings(t *testing.T) {
	if domain.AbsentUpgrade("11111111-1111-4111-8111-111111111111").Time != 46800 {
		t.Fatal("tenant slot differs from 1.21.1")
	}
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		t.Error("settings unexpectedly contacted daemon", c.Path)
		http.NotFound(w, r)
	})
	c := serve(t, d)
	c.Login()
	const path = ws + "plugin/auto-upgrade/"
	get := func(kind string) obj {
		t.Helper()
		res := c.JSON("GET", path+"fetch?category="+kind, nil, 200)
		if res["category"] != kind {
			t.Fatal(res)
		}
		return res["auto_upgrade"].(obj)
	}
	set := func(policy obj, want int) {
		t.Helper()
		res := c.JSON("POST", path+"change", obj{"category": "model", "auto_upgrade": policy}, want)
		if want == 200 && res["success"] != true {
			t.Fatal(res)
		}
	}
	exclude := func(kind, id string) {
		t.Helper()
		if c.JSON("POST", path+"exclude", obj{"category": kind, "plugin_id": id}, 200)["success"] != true {
			t.Fatal("exclude")
		}
	}
	if got := get("model"); got["strategy_setting"] != "latest" || got["upgrade_mode"] != "exclude" {
		t.Fatal("fresh workspace model setting", got)
	}
	if got := get("tool"); got["strategy_setting"] != "fix_only" {
		t.Fatal("fresh workspace tool setting", got)
	}
	// Older workspaces may predate per-category settings. Reads must
	// return the disabled fallback without materializing defaults.
	pgtest.Exec(t, c.Storage.PG, "DELETE FROM tenant_plugin_auto_upgrade_strategies WHERE tenant_id=$1", c.Tenant)
	if get("model")["strategy_setting"] != "disabled" {
		t.Fatal("non-disabled default")
	}
	var n int
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM tenant_plugin_auto_upgrade_strategies").Scan(&n); err != nil || n != 0 {
		t.Fatal("read wrote a setting", err)
	}
	c.JSON("GET", path+"fetch?category=unknown", nil, 400)
	set(obj{"strategy_setting": "unstable"}, 400)
	set(obj{"upgrade_mode": "invalid"}, 400)
	set(obj{"upgrade_mode": "all", "strategy_setting": "latest", "upgrade_time_of_day": 4500}, 200)
	exclude("model", "a/b")
	exclude("model", "a/b")
	exclude("model", "a/c")
	got := get("model")
	if got["strategy_setting"] != "latest" || got["upgrade_mode"] != "exclude" || got["upgrade_time_of_day"] != float64(4500) || !reflect.DeepEqual(got["exclude_plugins"], []any{"a/b", "a/c"}) {
		t.Fatal(got)
	}
	set(obj{"upgrade_mode": "partial", "include_plugins": []string{"a/b", "a/c"}}, 200)
	exclude("model", "a/c")
	exclude("tool", "a/d")
	if got := get("model"); !reflect.DeepEqual(got["include_plugins"], []any{"a/b"}) || got["upgrade_mode"] != "partial" {
		t.Fatal(got)
	}
	if got := get("tool"); !reflect.DeepEqual(got["exclude_plugins"], []any{"a/d"}) || got["strategy_setting"] != "fix_only" {
		t.Fatal(got)
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1", c.Tenant)
	set(obj{}, 403)
}
