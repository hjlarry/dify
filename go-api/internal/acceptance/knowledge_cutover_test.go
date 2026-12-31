package acceptance_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeFSActivation(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	var mu sync.Mutex
	var freezes, activations, lists int
	var freezeID, activationID string
	var tenant string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		trace := r.Header.Get("X-Trace-Id")
		if trace == "" {
			t.Error("missing trace")
		}
		if r.URL.Path == "/knowledge-spaces" {
			lists++
			if lists == 1 {
				_, _ = io.WriteString(w, `{"items":[{"id":"11111111-1111-1111-1111-111111111111","slug":"in-use","revision":1,"tenantId":"`+tenant+`"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[]}`)
			return
		}
		var data object
		if json.NewDecoder(r.Body).Decode(&data) != nil {
			t.Error("missing payload")
			return
		}
		const ts = "2026-11-10T21:00:00Z"
		data["namespaceId"], data["updatedAt"] = tenant, ts
		switch r.URL.Path {
		case "/internal/dify-integration/freeze":
			freezes++
			if freezes == 1 {
				freezeID = trace
				w.WriteHeader(503)
				_, _ = io.WriteString(w, `{}`)
				return
			}
			if freezeID != trace || data["freezeId"] != trace || data["freezeRevision"] != float64(5) {
				t.Error("changed freeze")
			}
			data["frozen"], data["frozenAt"] = true, ts
		case "/internal/dify-integration/activate":
			activations++
			if activations == 1 {
				activationID = trace
				w.WriteHeader(503)
				_, _ = io.WriteString(w, `{}`)
				return
			}
			if activationID != trace || data["activationId"] != trace || data["activationRevision"] != float64(7) {
				t.Error("changed activation")
			}
			data["active"], data["activatedAt"] = true, ts
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
			return
		}
		data["applied"], data["replayed"] = false, true
		_ = json.NewEncoder(w).Encode(data)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	stop := d.start("api")
	d.Login()
	mu.Lock()
	tenant = d.Tenant
	mu.Unlock()
	path := "knowledge-fs/spaces"
	check := func(version int, code int) {
		t.Helper()
		got := d.JSON("GET", path, nil, code)
		if code == 200 && (got["has_more"] != false || len(got["data"].([]any)) != 0) {
			t.Fatal(got)
		}
		if code == 503 && got["code"] != "knowledge_fs_operation_unavailable" {
			t.Fatal(got)
		}
		var v, count int
		var enabled bool
		err := db.QueryRow(t.Context(), `SELECT cas_version,product_routes_enabled,(SELECT count(*) FROM knowledge_fs_control_spaces WHERE tenant_id=$1 AND state='deleted') FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1`, tenant).Scan(&v, &enabled, &count)
		if err != nil || v != version || enabled != (version == 7) || count != 1 {
			t.Fatal(v, enabled, count, err)
		}
	}
	check(4, 503)
	check(4, 503)
	stop()
	stop = d.start("api")
	check(6, 503)
	stop()
	for range 2 {
		result := d.controlCommand("greenfield-initialize", "--tenant-id", tenant)
		if result["cas_version"] != float64(7) || result["phase"] != "cutover" || result["feature_state"].(object)["product_routes_enabled"] != true {
			t.Fatal(result)
		}
	}
	d.start("api")
	check(7, 200)
	check(7, 200)
	if _, err := db.Exec(t.Context(), `UPDATE knowledge_fs_workspace_cutover_ledgers SET source_task_watermark=1 WHERE tenant_id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	d.operatorCommand(false, "", spaceCommand, "greenfield-initialize", "--tenant-id", tenant)
	if _, err := db.Exec(t.Context(), `UPDATE knowledge_fs_workspace_cutover_ledgers SET source_task_watermark=0 WHERE tenant_id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `UPDATE tenant_account_joins SET role='admin' WHERE tenant_id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	d.operatorCommand(false, "", spaceCommand, "greenfield-initialize", "--tenant-id", tenant)
	mu.Lock()
	defer mu.Unlock()
	if lists != 4 || freezes != 2 || activations != 2 {
		t.Fatal(lists, freezes, activations)
	}
}
