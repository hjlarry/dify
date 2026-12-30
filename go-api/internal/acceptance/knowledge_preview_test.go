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

func TestKnowledgeWebsitePreview(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, sourceDaemon(t))
	const path = "/namespace/source-preview-jobs"
	const fingerprint = "abcd"
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		job := strings.TrimPrefix(r.URL.Path, path+"/")
		status := job
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error("missing grant")
		}
		if r.Method == "POST" {
			var body object
			if r.URL.Path != path || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 7 || body["rootUrl"] != "https://unit.test" || len(body["configurationFingerprint"].(string)) != 64 {
				t.Error(body)
			}
			status, job = "queued", "first"
		}
		if job == "unknown" {
			w.WriteHeader(404)
			_, _ = w.Write([]byte("{}"))
			return
		}
		if r.Method == "DELETE" {
			status = "canceled"
		}
		_ = json.NewEncoder(w).Encode(object{"jobId": job, "configurationFingerprint": fingerprint, "status": status, "expiresAt": "2027-06-01T00:00:00Z", "pages": []object{{"sourceUrl": "https://unit.test", "pageId": "page", "title": "Demo"}}})
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.cutoverSpaces(db)
	const root = "knowledge-fs/source-provider-preview/jobs"
	in := object{"kind": "website_crawl", "credentialId": uuid.NewString(), "pluginId": sourcePluginID, "provider": "web", "datasource": "entry"}
	d.JSON("POST", root, in, 403)
	in["credentialId"] = d.bindSource("web")
	if got := d.JSON("POST", root, in, 400); got["code"] != "bad_request" {
		t.Fatal(got)
	}
	if calls.Load() != 0 {
		t.Fatal("invalid preview reached the service")
	}
	in["parameters"] = object{"url": "https://unit.test"}
	if got := d.JSON("POST", root, in, 202); got["status"] != "pending" || got["job_id"] != "first" {
		t.Fatal(got)
	}
	for _, status := range []string{"queued", "running", "completed", "consumed", "failed", "canceled"} {
		got := d.JSON("GET", root+"/"+status, nil, 200)
		want := status
		switch status {
		case "queued":
			want = "pending"
		case "consumed":
			want = "completed"
		}
		result, _ := got["result"].(object)
		if got["status"] != want || (result != nil) != (want == "completed") {
			t.Fatal(got)
		}
		if result != nil && (result["configuration_fingerprint"] != fingerprint || result["pages"].([]any)[0].(object)["page_id"] != "page") {
			t.Fatal(got)
		}
	}
	if got := d.JSON("DELETE", root+"/first", nil, 200); got["status"] != "canceled" || got["result"] != nil {
		t.Fatal(got)
	}
	if got := d.JSON("GET", root+"/unknown", nil, 404); got["code"] != "not_found" {
		t.Fatal(got)
	}
}
func TestKnowledgeDatasourcePreview(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, sourceDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.start("api")
	d.Login()
	const path = "knowledge-fs/source-provider-preview"
	in := object{"pluginId": sourcePluginID, "provider": "docs", "credentialId": d.bindSource("docs"), "datasource": "entry", "kind": "online_document", "parameters": object{"limit": 1}}
	got := d.JSON("POST", path, in, 200)
	docs := got["documents"].([]any)
	if got["next_cursor"] != "more" || len(docs) != 2 || docs[0].(object)["provider_item_id"] != `["s","a"]` || docs[1].(object)["name"] != "doc" || docs[1].(object)["has_children"] != true {
		t.Fatal(got)
	}
	in["kind"] = "website_crawl"
	d.JSON("POST", path, in, 400)
	in["provider"], in["kind"], in["parameters"] = "drive", "online_drive", object{"prefix": "dir", "max_keys": 20}
	d.JSON("POST", path, in, 403)
	in["credentialId"] = d.bindSource("drive")
	got = d.JSON("POST", path, in, 200)
	files := got["files"].([]any)
	if len(files) != 1 || files[0].(object)["provider_item_id"] != `["","file"]` || files[0].(object)["mime_type"] != nil || files[0].(object)["size"] != 2.0 || got["next_page_parameters"] != nil {
		t.Fatal(got)
	}
}
