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
func TestKnowledgeRevisionChunks(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	asset, document, chunkID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	const at = "2026-05-01T08:00:00Z"
	revision := object{"contentHash": "checksum", "createdAt": at, "documentAssetId": asset, "documentAssetVersion": 3, "documentId": document, "knowledgeSpaceId": remote, "mimeType": "text/plain", "revision": 3, "sizeBytes": 42, "state": "active"}
	chunk := object{"createdAt": at, "id": chunkID, "documentId": document, "documentRevision": 3, "enabled": true, "knowledgeSpaceId": remote, "ordinal": 0, "parseElementIds": []string{"p"}, "text": "content", "tokenCount": 1, "userMetadata": object{}}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		path, ok := strings.CutPrefix(r.URL.Path, "/knowledge-spaces/"+remote+"/documents/")
		if !ok || r.Method != "GET" {
			t.Error(r.URL)
		}
		q := r.URL.Query()
		if q.Get("cursor") == "web" && q.Has("limit") || q.Get("cursor") == "v1" && q.Get("limit") != "3" {
			t.Error(r.URL)
		}
		var out object
		switch path {
		case asset + "/outline":
			out = object{"artifactHash": "hash", "createdAt": at, "documentAssetId": asset, "id": "outline", "knowledgeSpaceId": remote, "metadata": object{}, "nodes": []any{}, "outlineVersion": "v1", "parseArtifactId": "parsed", "version": 3}
		case document + "/revisions":
			out = object{"data": []object{revision}}
		case document + "/revisions/3/chunks":
			if q.Get("query") != "hello world" {
				t.Error(r.URL)
			}
			out = object{"data": []object{chunk}, "nextCursor": "more"}
		case document + "/revisions/3/chunks/" + chunkID:
			out = chunk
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
	path := base + "/documents/" + document + "/revisions"
	for _, token := range []string{"", datasetKey} {
		d.spaceRequest(token, "GET", path+"/1/chunks?query=", nil, "", 400)
		d.spaceRequest(token, "GET", path+"/-2/chunks", nil, "", 404)
	}
	if calls.Load() != 0 {
		t.Fatal("forwarded invalid revision or query")
	}
	for _, token := range []string{"", datasetKey} {
		cursor := "v1"
		if token == "" {
			cursor = "web"
		}
		q := "?limit=3&cursor=" + cursor
		if row := d.spaceRequest(token, "GET", base+"/documents/"+asset+"/outline", nil, "", 200); row["document_asset_id"] != asset {
			t.Fatal(row)
		}
		if row := d.spaceRequest(token, "GET", path+q, nil, "", 200)["data"].([]any)[0].(object); row["revision"] != 3.0 {
			t.Fatal(row)
		}
		if row := d.spaceRequest(token, "GET", path+"/003/chunks"+q+"&query=hello+world", nil, "", 200); row["next_cursor"] != "more" || row["data"].([]any)[0].(object)["kind"] != "chunk" {
			t.Fatal(row)
		}
		if row := d.spaceRequest(token, "GET", path+"/3/chunks/"+chunkID, nil, "", 200); row["text"] != "content" || row["document_revision"] != 3.0 {
			t.Fatal(row)
		}
	}
}
func TestKnowledgeCompilationJobs(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	job, asset := uuid.NewString(), uuid.NewString()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("knowledgeSpaceId") != remote || r.Header.Get("Idempotency-Key") != "" {
			t.Error(r.URL)
		}
		stage := map[string]string{"GET /jobs/" + job: "failed", "DELETE /jobs/" + job: "canceled", "POST /jobs/" + job + "/retry": "queued"}[r.Method+" "+r.URL.Path]
		if stage == "" {
			t.Error(r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(object{"id": job, "knowledgeSpaceId": remote, "documentAssetId": asset, "version": 2, "createdAt": 123.25, "updatedAt": 145.5, "stage": stage, "executionAttempts": 1, "maxExecutionAttempts": 3})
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
	for _, k := range []string{"", datasetKey} {
		for _, action := range []struct{ method, path, state string }{{"GET", "", "failed"}, {"DELETE", "", "canceled"}, {"POST", "/retry", "queued"}} {
			got := d.spaceRequest(k, action.method, base+"/jobs/"+job+action.path, nil, "ignore-me", 200)
			if got["document_asset_id"] != asset || got["stage"] != action.state || got["execution_attempts"] != 1.0 || got["created_at"] != 123.25 {
				t.Fatal(got)
			}
		}
	}
}
