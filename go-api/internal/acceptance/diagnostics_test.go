package acceptance_test

import (
	"encoding/json"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAdminDiagnostics(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.env = append(d.env, "ADMIN_API_KEY=local-only", "DEPLOY_ENV=TESTING")
	d.start("api")
	read := func(key, path string, status int) object {
		t.Helper()
		raw, h := d.service(key, "GET", path, nil, status)
		if h.Get("X-Version") != "1.21.1" || h.Get("X-Env") != "TESTING" || h.Get("Cache-Control") != "no-store" {
			t.Fatal(h)
		}
		var body object
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	for _, path := range []string{"/threads", "/db-pool-stat"} {
		for _, key := range []string{"", "wrong"} {
			if got := read(key, path, 401); got["code"] != "unauthorized" || got["pid"] != nil {
				t.Fatal(got)
			}
		}
	}
	stats := read("local-only", "/db-pool-stat", 200)
	if len(stats) != 7 || stats["pool_size"].(float64) < 1 || stats["checked_in_connections"].(float64) < 0 || stats["checked_out_connections"].(float64) < 0 || stats["overflow_connections"] != 0.0 || stats["recycle_time"].(float64) <= 0 || stats["connection_timeout"] == nil {
		t.Fatal(stats)
	}
	threads := read("local-only", "/threads", 200)
	rows := threads["threads"].([]any)
	if threads["pid"] != stats["pid"] || len(rows) == 0 || threads["thread_num"] != float64(len(rows)) {
		t.Fatal("thread snapshot")
	}
	for _, raw := range rows {
		row := raw.(object)
		if len(row) != 3 || row["id"].(float64) <= 0 || row["name"] == "" || row["is_alive"] != true {
			t.Fatal(row)
		}
	}
}
