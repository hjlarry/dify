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

func TestKnowledgeDocumentReads(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	asset, document, job := uuid.NewString(), uuid.NewString(), uuid.NewString()
	const at = "2026-05-01T08:00:00Z"
	file := object{"createdAt": at, "filename": "a.txt", "id": asset, "knowledgeSpaceId": remote, "metadata": object{"userKey": true}, "mimeType": "text/plain", "objectKey": "path/to/a.txt", "parserStatus": "parsed", "sha256": "checksum", "sizeBytes": 42, "version": 3}
	logical := object{"createdAt": at, "updatedAt": at, "id": document, "knowledgeSpaceId": remote, "active": object{"contentHash": "checksum", "createdAt": at, "documentAssetId": asset, "documentAssetVersion": 3, "documentId": document, "knowledgeSpaceId": remote, "mimeType": "text/plain", "revision": 3, "sizeBytes": 42, "state": "active"}, "activeRevision": 3, "rowVersion": 4, "status": "ready", "title": "文件", "userMetadata": object{}}
	task := object{"id": job, "createdAt": at, "updatedAt": at, "documentId": document, "documentRevision": 3, "knowledgeSpaceId": remote, "progressPercent": 100, "stage": "published", "state": "succeeded"}
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		path, scoped := strings.CutPrefix(r.URL.Path, "/knowledge-spaces/"+remote)
		q := r.URL.Query()
		if r.Method != "GET" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || !scoped && q.Get("knowledgeSpaceId") != remote {
			t.Error(r.URL)
		}
		var out object
		switch path {
		case "/documents":
			if q.Get("cursor") == "web" && q.Has("limit") || q.Get("cursor") == "v1" && q.Get("limit") != "5" {
				t.Error(r.URL)
			}
			out = object{"data": []object{file}, "nextCursor": "next"}
		case "/documents/" + asset:
			out = file
		case "/logical-documents":
			if q.Get("limit") != "50" || q.Get("cursor") == "web" && (q.Get("query") != "name" || q.Get("status") != "queued") {
				t.Error(r.URL)
			}
			out = object{"data": []object{logical}}
		case "/logical-documents/" + document:
			out = logical
		case "/document-references/resolve":
			if q.Get("documentAssetId") != asset || q.Get("documentAssetVersion") != "3" || len(q) != 2 {
				t.Error(r.URL)
			}
			out = object{"documentId": document, "revision": 3}
		case "/documents/" + document + "/processing-tasks":
			if q.Get("limit") != "50" {
				t.Error(r.URL)
			}
			out = object{"data": []object{task}}
		case "/documents/" + document + "/processing-tasks/" + job:
			out = task
		case "/bulk-jobs/" + job:
			out = object{"id": job, "createdAt": at, "updatedAt": at, "knowledgeSpaceId": remote, "type": "document_reindex", "canceledItems": 0, "completedItems": 1, "totalItems": 1, "failedItemIds": []string{}, "failedItems": 0, "status": "completed"}
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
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

	base := "spaces/" + control
	d.spaceRequest("", "GET", base+"/documents?limit=0", nil, "", 400)
	d.spaceRequest(datasetKey, "GET", base+"/logical-documents?query=q", nil, "", 400)
	d.spaceRequest("", "GET", base+"/document-references/resolve?document_asset_id="+asset+"&document_asset_version=0", nil, "", 400)
	if requests.Load() != 0 {
		t.Fatal("invalid request forwarded")
	}
	for _, token := range []string{"", datasetKey} {
		get := func(path string) object { return d.spaceRequest(token, "GET", base+path, nil, "", 200) }
		cursor, filter := "v1", ""
		if token == "" {
			cursor, filter = "web", "&query=+name+&status=queued"
		}
		page := get("/documents?limit=5&cursor=" + cursor)
		if page["next_cursor"] != "next" || page["data"].([]any)[0].(object)["object_key"] != "path/to/a.txt" {
			t.Fatal(page)
		}
		if got := get("/documents/" + asset); got["metadata"].(object)["userKey"] != true || got["size_bytes"] != 42.0 {
			t.Fatal(got)
		}
		if got := get("/logical-documents?cursor=" + cursor + filter)["data"].([]any)[0].(object); got["active_revision"] != 3.0 || got["enabled"] != true {
			t.Fatal(got)
		}
		if got := get("/logical-documents/" + document); got["row_version"] != 4.0 {
			t.Fatal(got)
		}
		if got := get("/document-references/resolve?document_asset_id=" + asset + "&document_asset_version=3"); got["document_id"] != document {
			t.Fatal(got)
		}
		if got := get("/bulk-jobs/" + job); got["completed_items"] != 1.0 {
			t.Fatal(got)
		}
	}
	path := base + "/logical-documents/" + document + "/processing-tasks"
	if got := d.spaceRequest(datasetKey, "GET", path, nil, "", 200); len(got["data"].([]any)) != 1 {
		t.Fatal(got)
	}
	if got := d.spaceRequest(datasetKey, "GET", path+"/"+job, nil, "", 200); got["document_id"] != document || got["stage"] != "published" {
		t.Fatal(got)
	}
}
