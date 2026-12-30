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

func TestKnowledgeSpaceUpdate(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	var writes, reads, mode atomic.Int32
	var firstToken atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("Authorization")
		if !strings.HasPrefix(token, "Bearer ") {
			t.Error("missing capability")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "PATCH" && r.URL.Path == "/knowledge-spaces/"+remote:
			var row object
			if json.NewDecoder(r.Body).Decode(&row) != nil || len(row) != 4 || row["iconRef"] != "builtin:book" || row["name"] != "测试" || row["description"] != "" {
				t.Error(row)
			}
			n := writes.Add(1)
			if n == 1 {
				firstToken.Store(token)
				if row["expectedRevision"] != float64(1) {
					t.Error(row)
				}
			} else if n == 2 {
				if firstToken.Load() == token || row["expectedRevision"] != float64(4) {
					t.Error("stale retry", row)
				}
			}
			if mode.Load() == 1 || mode.Load() == 2 || n == 1 {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":"private"}`))
				return
			}
			result := object{"id": remote, "revision": 5}
			if mode.Load() == 3 {
				result["revision"] = true
			}
			if mode.Load() == 4 {
				result["id"] = uuid.NewString()
			}
			_ = json.NewEncoder(w).Encode(result)
		case r.Method == "POST" && r.URL.Path == "/internal/knowledge-spaces/product-summaries/batch":
			n := reads.Add(1)
			if mode.Load() == 2 {
				w.WriteHeader(503)
				return
			}
			revision := 5
			if n == 1 {
				revision = 4
			}
			_ = json.NewEncoder(w).Encode(object{"items": []object{{"knowledgeSpaceId": remote, "name": "测试", "slug": "test", "revision": revision}}})
		default:
			t.Error(r.Method, r.URL)
			w.WriteHeader(400)
		}
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	root := "knowledge-fs/spaces/" + control
	patch := func(status int, data object) object { return d.JSON("PATCH", root, data, status) }
	for _, bad := range []object{{"name": ""}, {"icon": "bad!"}, {"icon_background": "#FFF"}, {"description": strings.Repeat("x", 2001)}, {"visibility": "all"}, {"expectedRevision": 4}, {"knowledge_space_id": remote}} {
		patch(400, bad)
	}
	body := object{"name": "测试", "icon": "builtin:book", "description": "", "icon_background": "#ABC123", "visibility": "all_team_members"}
	patch(503, body)
	if writes.Load()+reads.Load() != 0 {
		t.Fatal("zero revision sent")
	}
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET knowledge_space_revision=1 WHERE id=$1`, control)
	out := patch(200, body)
	summary, _ := out["technical_summary"].(object)
	if writes.Load() != 2 || reads.Load() != 2 || out["visibility"] != "all_team_members" || summary["icon_background"] != "#ABC123" || summary["revision"] != float64(5) {
		t.Fatal(out, writes.Load(), reads.Load())
	}
	patch(200, object{"icon": nil, "description": nil})
	if writes.Load() != 2 || reads.Load() != 3 {
		t.Fatal("unexpected side effect")
	}
	body["visibility"] = "only_me"
	body["icon_background"] = "#000000"
	for i, want := range []int{409, 409, 503, 503} {
		mode.Store(int32(i + 1))
		if got := patch(want, body); i < 2 && got["code"] != "knowledge_fs_conflict" {
			t.Fatal(got)
		}
	}
	if writes.Load() != 7 || reads.Load() != 5 {
		t.Fatal(writes.Load(), reads.Load())
	}
	var version int
	if err := db.QueryRow(t.Context(), `SELECT resource_version FROM knowledge_fs_control_spaces WHERE id=$1 AND knowledge_space_revision=5 AND icon_background='#ABC123' AND visibility='only_me'`, control).Scan(&version); err != nil || version != 5 {
		t.Fatal(err, version)
	}
}
