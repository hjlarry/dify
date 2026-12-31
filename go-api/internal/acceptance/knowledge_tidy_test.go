package acceptance_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// spec: knowledge-tidy/progress-line
// spec: knowledge-tidy/documents-failed
// spec: knowledge-tidy/reader-calls-the-api
func TestKnowledgeTidy(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	var calls atomic.Int32
	id := strings.Repeat("a", 64)
	doc := uuid.NewString()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.URL)
		}
		evidence := object{"documentId": doc, "revision": 1, "title": "article", "chunkId": "chunk", "start": 0, "end": 4, "text": "body"}
		item := object{"id": id, "kind": "conflict", "left": evidence, "right": evidence, "reason": "outdated", "similarity": nil, "status": "open", "revision": 1, "actionId": nil, "createdAt": "2026-01-01T00:00:00Z"}
		settings := object{"enabled": false, "conflicts": true, "revision": 2, "lastError": nil, "updatedAt": "2026-01-01T00:00:00Z"}
		var out object
		q := r.URL.Query()
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/knowledge-spaces/"+remote+"/tidy") {
		case "GET /settings":
			out = settings
		case "PATCH /settings":
			var data object
			if json.NewDecoder(r.Body).Decode(&data) != nil || data["acknowledgeTokenUsage"] != true || data["enabled"] != true || data["expectedRevision"] != 2.0 || len(data) != 3 {
				t.Error(data)
			}
			settings["enabled"] = true
			out = settings
		case "GET /summary":
			out = object{
				"documents":  object{"complete": 4, "pending": 1, "scanning": 1, "failed": 2},
				"modelCalls": 5,
				"current":    object{"documentId": doc, "title": "article", "passagesDone": 179, "passagesTotal": 285},
				"findings":   []any{object{"kind": "similar", "status": "open", "count": 2}},
			}
		case "GET /scans":
			if q.Get("cursor") != doc || q.Get("state") != "failed" {
				t.Error(q)
			}
			out = object{"items": []any{}, "nextCursor": nil}
		case "GET /findings":
			if q.Get("cursor") != id || q.Get("kind") != "conflict" {
				t.Error(q)
			}
			card := object{"enabled": true, "sizeBytes": 4, "mimeType": "text/plain", "title": "article", "publishedAt": "2026-01-01T00:00:00Z"}
			out = object{"items": []any{item}, "documents": object{doc: card}, "nextCursor": id}
		case "POST /findings/" + id + "/actions":
			var raw object
			if json.NewDecoder(r.Body).Decode(&raw) != nil {
				t.Error("action body")
			}
			if raw["action"] == "adopt" {
				w.WriteHeader(409)
				out = object{"failure": object{"code": "KNOWLEDGE_FS_CONFLICT", "category": "conflict", "retryPolicy": "manual", "action": "retry", "message": "private", "parameters": object{"status": "stale_revision"}}}
			} else {
				if raw["action"] != "review" || raw["also"].([]any)[0].(object)["documentId"] != doc {
					t.Error(raw)
				}
				item["status"] = "reviewed"
				out = item
			}
		case "POST /retry":
			out = object{"resumed": 2}
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	call := func(method, path string, body any, status int) object {
		t.Helper()
		return d.spaceRequest("", method, "spaces/"+control+"/tidy/"+path, body, "", status)
	}
	action := "findings/" + id + "/actions"
	call("PATCH", "settings", object{"enabled": true, "expectedRevision": 2}, 400)
	call("PATCH", "settings", object{"enabled": true, "expected_revision": 2, "conflicts": false}, 400)
	call("GET", "findings?cursor=BAD", nil, 400)
	call("GET", "scans?state=open", nil, 400)
	for _, bad := range []object{
		{"action": "adopt", "expectedRevision": 1, "documentId": doc, "replacement": " "},
		{"action": "dismiss", "expectedRevision": 1, "replacement": "a"},
		{"action": "review", "expectedRevision": 1, "also": []any{object{"action": "disable_document", "findingId": id, "expectedRevision": 1}}},
		{"action": "undo", "expectedRevision": 1, "also": []any{object{"action": "review", "findingId": id, "expectedRevision": 1}}},
	} {
		call("POST", action, bad, 400)
	}
	if calls.Load() != 0 {
		t.Fatal(calls.Load())
	}
	if row := call("GET", "settings", nil, 200); row["updatedAt"] == nil || row["revision"] != 2.0 {
		t.Fatal(row)
	}
	call("PATCH", "settings", object{"enabled": true, "expectedRevision": 2, "acknowledgeTokenUsage": true}, 200)
	summary := call("GET", "summary", nil, 200)
	current := summary["current"].(object)
	if summary["modelCalls"] != 5.0 || summary["documents"].(object)["failed"] != 2.0 ||
		current["documentId"] != doc || current["passagesDone"] != 179.0 || current["passagesTotal"] != 285.0 ||
		summary["findings"].([]any)[0].(object)["count"] != 2.0 {
		t.Fatal(summary)
	}
	call("GET", "scans?state=failed&cursor="+doc, nil, 200)
	page := call("GET", "findings?kind=conflict&cursor="+id, nil, 200)
	if page["nextCursor"] != id || page["documents"].(object)[doc].(object)["mimeType"] != "text/plain" || page["items"].([]any)[0].(object)["left"].(object)["chunkId"] != "chunk" {
		t.Fatal(page)
	}
	more := object{"expectedRevision": 1, "findingId": strings.Repeat("b", 64), "documentId": doc, "action": "disable_document"}
	if out := call("POST", action, object{"action": "review", "expectedRevision": 1, "also": []any{more}}, 200); out["status"] != "reviewed" {
		t.Fatal(out)
	}
	conflict := call("POST", action, object{"action": "adopt", "expectedRevision": 1, "documentId": doc, "replacement": "edit"}, 409)
	if conflict["details"].(object)["parameters"].(object)["status"] != "stale_revision" || conflict["message"] == "private" {
		t.Fatal(conflict)
	}
	if row := call("POST", "retry", nil, 200); row["resumed"] != 2.0 {
		t.Fatal(row)
	}
	// This workspace member can read the space but cannot mutate Tidy.
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET owner_account_id=gen_random_uuid(),visibility='all_team_members' WHERE id=$1`, control)
	call("GET", "settings", nil, 200)
	before := calls.Load()
	call("PATCH", "settings", object{"enabled": false, "expectedRevision": 2}, 403)
	call("POST", "retry", nil, 403)
	call("POST", action, object{"action": "review", "expectedRevision": 1}, 403)
	if calls.Load() != before {
		t.Fatal("reader submitted a Tidy mutation")
	}
}
