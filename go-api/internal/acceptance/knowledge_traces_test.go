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

func TestKnowledgeTraces(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	id, own, other, deleted := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	var consolePage, apiPage atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.Method, r.URL)
		}
		if strings.HasPrefix(r.URL.Path, "/queries/") && q.Get("knowledgeSpaceId") != remote {
			t.Error("scope", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		images := []any{object{"uploadFileId": own, "byteSize": 100}, object{"uploadFileId": other, "name": "private", "preview_url": "private"}, object{"uploadFileId": deleted, "mimeType": "image/gif"}}
		when := "2026-11-30T05:00:00Z"
		var out object
		switch r.URL.Path {
		case "/knowledge-spaces/" + remote + "/quality/traces":
			if q.Get("source") != "agent" || q.Get("cursor") != "a/b" {
				t.Error(q)
			}
			switch q.Get("limit") {
			case "":
				consolePage.Store(true)
			case "13":
				apiPage.Store(true)
			default:
				t.Error(q)
			}
			trace := func() object {
				return object{"id": id, "createdAt": when, "query": "find", "source": "agent", "mode": "fast", "completed": true, "profile": object{}, "stages": []any{}, "scores": object{}, "resultCount": 1}
			}
			first := trace()
			first["queryImages"] = images
			out = object{"items": []any{first, trace()}, "nextCursor": "more"}
		case "/queries/" + id:
			out = object{"id": id, "createdAt": when, "query": "find", "mode": "auto", "steps": []any{object{"startedAt": when, "metadata": object{"someKey": 1}, "name": "query", "status": "ok"}}, "knowledgeSpaceId": remote, "queryImages": images}
		case "/queries/" + id + "/evidence", "/queries/" + id + "/conflicts", "/queries/" + id + "/missing":
			if q.Get("limit") != "100" || q.Get("cursor") != "next" {
				t.Error(q)
			}
			out = object{"items": []any{object{"path": "docs/one", "kind": "resource", "name": "one", "metadata": object{}}}, "truncated": false, "path": "docs"}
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
	root := "knowledge-fs/spaces/" + control

	d.JSON("PUT", root+"/external-access", object{"agent_enabled": false, "workflow_enabled": true, "service_api_enabled": true, "personal_agent_enabled": false}, 200)
	datasetKey := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	v1 := "/v1/" + root

	base := "spaces/" + control
	_, _ = v1, root
	for file, actor := range map[string]string{own: d.Account, other: uuid.NewString()} {
		pgtest.Exec(t, db, `INSERT INTO upload_files(id,tenant_id,created_by_role,created_by,storage_type,key,name,size,extension,mime_type)
  VALUES($1,$2,'account',$3,'local','img','pic.png',7,'png','image/png')`, file, d.Tenant, actor)
	}
	check := func(row object, console bool) {
		t.Helper()
		images := row["query_images"].([]any)
		first := images[0].(object)
		if first["byte_size"] != 100.0 || images[2].(object)["mime_type"] != "image/gif" {
			t.Fatal(images)
		}
		if console {
			if first["name"] != "pic.png" || first["mime_type"] != "image/png" || !strings.Contains(first["preview_url"].(string), "/files/"+own+"/file-preview?") {
				t.Fatal(images)
			}
			images = images[1:]
		}
		for _, image := range images {
			if v := image.(object); v["preview_url"] != nil || v["name"] != nil {
				t.Fatal(v)
			}
		}
	}
	for _, token := range []string{"", datasetKey} {
		list := base + "/traces"
		d.spaceHTTP(token, "GET", list+"?limit=101", nil, "", 400)
		d.spaceHTTP(token, "GET", list+"?source=other", nil, "", 400)
		page := d.spaceRequest(token, "GET", list+"?source=agent&cursor=a%2Fb&limit=13", nil, "", 200)
		rows := page["data"].([]any)
		check(rows[0].(object), token == "")
		if _, ok := rows[1].(object)["query_images"]; ok || page["next_cursor"] != "more" {
			t.Fatal(page)
		}
		detail := list + "/" + id
		got := d.spaceRequest(token, "GET", detail, nil, "", 200)
		check(got, token == "")
		if got["source"] != "retrieval_test" || got["steps"].([]any)[0].(object)["metadata"].(object)["someKey"] != 1.0 {
			t.Fatal(got)
		}
		for _, kind := range []string{"evidence", "conflicts", "missing"} {
			path := detail + "/" + kind
			d.spaceHTTP(token, "GET", path+"?limit=201", nil, "", 400)
			items := d.spaceRequest(token, "GET", path+"?cursor=next", nil, "", 200)
			if items["data"].([]any)[0].(object)["path"] != "docs/one" {
				t.Fatal(items)
			}
		}
	}
	if !consolePage.Load() || !apiPage.Load() {
		t.Fatal("trace pagination")
	}
}
