package transport_test

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestMCPServerManagement(t *testing.T) {
	f := setup(t)
	root := strings.TrimSuffix(f.workflow("workflow"), "/workflows")
	path := root + "/server"
	other := strings.TrimSuffix(f.workflow("advanced-chat"), "/workflows") + "/server"
	if initial := f.call("GET", path, "", 200); len(initial) != 0 {
		t.Fatal(initial)
	}
	f.call("POST", path+"/refresh", "{}", 404)
	f.call("POST", path, "{}", 422)
	payload := `{"parameters":{"input":"描述"},"description":"Published","status":"inactive"}`
	var wg sync.WaitGroup
	var created atomic.Int32
	for range 8 {
		wg.Go(func() {
			status, _, err := f.send("POST", path, payload)
			if err != nil || status != 201 && status != 409 {
				t.Errorf("create: %d %v", status, err)
			}
			if status == 201 {
				created.Add(1)
			}
		})
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Fatal("non-exclusive creation", created.Load())
	}
	server := f.call("GET", path, "", 200)
	if server["name"] != "API" || server["description"] != "Published" || server["status"] != "active" ||
		server["parameters"].(map[string]any)["input"] != "描述" || server["created_at"].(float64) <= 0 || len(server["server_code"].(string)) != 16 {
		t.Fatal(server)
	}
	change := fmt.Sprintf(`{"id":%q,"parameters":{},"status":"inactive"}`, server["id"])
	f.call("POST", other, payload, 201)
	f.call("PUT", other, change, 404)
	f.call("PUT", path, strings.ReplaceAll(change, "inactive", "bogus"), 422)
	stopped := f.call("PUT", path, change, 200)
	if stopped["description"] != "" || stopped["status"] != "inactive" {
		t.Fatal(stopped)
	}
	noStatus := fmt.Sprintf(`{"id":%q,"parameters":{"query":"question"}}`, server["id"])
	f.call("PUT", path, noStatus, 200)
	updated := f.call("POST", path+"/refresh", "{}", 200)
	if updated["server_code"] == server["server_code"] || updated["status"] != "inactive" || updated["parameters"].(map[string]any)["query"] != "question" {
		t.Fatal(updated)
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1", f.tenant)
	f.call("GET", path, "", 200)
	f.call("POST", path+"/refresh", "{}", 403)
	f.call("PUT", path, change, 403)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='owner' WHERE tenant_id=$1", f.tenant)
	f.call("DELETE", root, "", 204)
	f.call("GET", path, "", 404)
	var n int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM app_mcp_servers WHERE id=$1 OR server_code=$2", server["id"], server["server_code"]).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
