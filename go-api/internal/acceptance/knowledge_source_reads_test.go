package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeSourceReads(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, other, remote := uuid.NewString(), uuid.NewString(), uuid.NewString()
	source, run := uuid.NewString(), uuid.NewString()
	const at = "2026-05-01T08:00:00Z"
	detail := object{"id": source, "name": "Wiki", "type": "web", "uri": "https://source.test", "metadata": object{"providerField": true}, "permissionScope": []string{}, "knowledgeSpaceId": remote, "version": 2, "status": "disabled", "createdAt": at, "updatedAt": at}
	policy := object{"id": "policy", "sourceId": source, "knowledgeSpaceId": remote, "mode": "interval", "enabled": true, "expectedSourceVersion": 2, "revision": 3, "createdAt": at, "updatedAt": at}
	workflow := object{"id": run, "sourceId": source, "knowledgeSpaceId": remote, "state": "queued", "kind": "crawl", "checkpoint": "initial", "executionAttempts": 0, "maxExecutionAttempts": 3, "progressCompleted": 0, "progressFailed": 0, "progressSkipped": 0, "createdAt": at, "updatedAt": at}
	rows := []struct {
		path, params, wire, field string
		reply                     object
	}{
		{"/sources", "?cursor=a&limit=55&limit=999", "cursor=a&limit=55", "data", object{"items": []object{detail}, "nextCursor": "next"}},
		{"/sources/" + source, "", "", "permission_scope", detail},
		{"/sources/" + source + "/sync-policy", "", "", "expected_source_version", policy},
		{"/sources/" + source + "/pages", "?view=tree&parentId=a%2Fb", "limit=50&parentId=a%2Fb&view=tree", "workspaces", object{"workspaces": []any{}}},
		{"/sources/" + source + "/files", "?max_keys=005&continuationToken=abc", "continuationToken=abc&maxKeys=5", "buckets", object{"buckets": []any{}}},
		{"/source-providers", "", "", "data", object{"data": []any{}}},
		{"/source-connections", "?limit=150", "limit=150", "data", object{"data": []any{}}},
		{"/source-workflows/" + run, "", "", "progress_completed", workflow},
		{"/source-workflows/" + run + "/pages", "", "limit=50", "data", object{"items": []any{}}},
		{"/source-workflows", "?sourceId=" + source, "limit=50&sourceId=" + source, "data", object{"items": []object{workflow}}},
	}
	var calls, mode atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error("unexpected request")
		}
		w.Header().Set("Content-Type", "application/json")
		switch mode.Load() {
		case 1:
			w.WriteHeader(422)
			_, _ = w.Write([]byte(`{"failure":{"code":"DOCUMENT_COMPILATION_FAILED","category":"conflict","message":"private","trace_id":"ref-4","retry_policy":"manual"},"violations":[{"code":"bad_field","path":["sources",0],"input":"private"}]}`))
			return
		case 2:
			_ = json.NewEncoder(w).Encode(object{"items": []object{{"id": "invalid"}}})
			return
		}
		for _, row := range rows {
			path := "/knowledge-spaces/" + remote + row.path
			if row.path == "/source-providers" {
				path = row.path
			}
			if path == r.URL.Path {
				if r.URL.RawQuery != row.wire {
					t.Error(row.path, r.URL.RawQuery, row.wire)
				}
				_ = json.NewEncoder(w).Encode(row.reply)
				return
			}
		}
		t.Error("unmatched", r.URL)
		w.WriteHeader(404)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.seedSpace(db, other, uuid.NewString())
	d.cutoverSpaces(db)
	root := "knowledge-fs/spaces/" + control
	key := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	service := func(token, path string, status int) object {
		t.Helper()
		b, h := d.service(token, "GET", "/v1/knowledge-fs/spaces/"+path, nil, status)
		var out object
		if h.Get("Cache-Control") != "no-store" || json.Unmarshal(b, &out) != nil || strings.Contains(string(b), "private") {
			t.Fatal(h, string(b))
		}
		return out
	}
	service("", control+"/sources", 401)
	service("unknown", control+"/sources", 401)
	if row := service(key, uuid.NewString()+"/sources", 401); row["code"] != "knowledge_fs_invalid_credential" {
		t.Fatal(row)
	}
	change := func(id string, enabled bool) {
		d.JSON("PUT", "knowledge-fs/spaces/"+id+"/external-access", object{"service_api_enabled": enabled, "agent_enabled": false, "workflow_enabled": false}, 200)
	}
	change(control, false)
	change(other, true)
	service(key, control+"/sources", 403)
	service(key, other+"/sources", 403)
	change(control, true)
	if row := service(key, control+"/sources?limit=150", 400); row["violations"] == nil {
		t.Fatal(row)
	}
	d.JSON("GET", root+"/sources?limit=201", nil, 400)
	d.JSON("GET", root+"/sources/"+source+"/pages?parent_id=abc", nil, 400)
	if calls.Load() != 0 {
		t.Fatal("invalid request reached KnowledgeFS")
	}
	for _, row := range rows {
		suffix := row.path + row.params
		api := service(key, control+suffix, 200)
		if _, ok := api[row.field]; !ok {
			t.Fatal(row, api)
		}
		if row.path != "/source-workflows" {
			console := d.JSON("GET", root+suffix, nil, 200)
			a, _ := json.Marshal(api)
			b, _ := json.Marshal(console)
			if string(a) != string(b) {
				t.Fatal(row, api, console)
			}
		}
	}
	if calls.Load() != 19 {
		t.Fatal(calls.Load())
	}
	mode.Store(1)
	if result := service(key, control+"/sources", 422); result["failure"] == nil || result["details"] != nil || result["violations"] == nil {
		t.Fatal(result)
	}
	if result := d.JSON("GET", root+"/sources", nil, 422); result["failure"] == nil || result["details"] == nil || result["violations"] != nil {
		t.Fatal(result)
	}
	mode.Store(2)
	service(key, control+"/sources", 502)
	d.JSON("GET", root+"/sources", nil, 503)
	change(control, false)
	service(key, control+"/sources", 403)
}
