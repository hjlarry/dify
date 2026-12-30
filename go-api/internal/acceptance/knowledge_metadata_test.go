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

func TestKnowledgeDocumentEdits(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	asset, document, field := uuid.NewString(), uuid.NewString(), uuid.NewString()
	const at = "2026-05-01T08:00:00Z"
	logical := object{"createdAt": at, "updatedAt": at, "id": document, "knowledgeSpaceId": remote, "active": object{"contentHash": "checksum", "createdAt": at, "documentAssetId": asset, "documentAssetVersion": 3, "documentId": document, "knowledgeSpaceId": remote, "mimeType": "text/plain", "revision": 3, "sizeBytes": 42, "state": "active"}, "activeRevision": 3, "rowVersion": 4, "status": "ready", "title": "文件", "userMetadata": object{}}
	meta := object{"createdAt": at, "updatedAt": at, "id": field, "name": "topic", "count": 0, "rowVersion": 1, "type": "string"}
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		path, ok := strings.CutPrefix(r.URL.Path, "/knowledge-spaces/"+remote)
		if !ok || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.URL)
		}
		var in object
		if r.Method == "POST" || r.Method == "PATCH" {
			if json.NewDecoder(r.Body).Decode(&in) != nil {
				t.Error("body")
			}
		}
		out := logical
		switch r.Method + " " + path {
		case "GET /metadata-fields":
			if r.URL.Query().Get("limit") != "100" {
				t.Error(r.URL)
			}
			out = object{"data": []object{meta}}
		case "POST /metadata-fields":
			if in["name"] != "topic" || in["type"] != "string" {
				t.Error(in)
			}
			out = meta
		case "PATCH /metadata-fields/" + field:
			if in["expectedRowVersion"] != 0.0 || in["name"] != "topic" {
				t.Error(in)
			}
			out = meta
		case "DELETE /metadata-fields/" + field:
			if r.URL.RawQuery != "expectedRowVersion=1" {
				t.Error(r.URL)
			}
			out = object{"deleted": true}
		case "PATCH /documents/" + document + "/metadata":
			patch := in["patch"].(object)
			if val, ok := patch["clearKey"]; !ok || val != nil || patch["newKey"] != "a" || in["expectedRowVersion"] != 3.0 {
				t.Error(in)
			}
		case "PATCH /logical-documents/" + document + "/availability":
			if in["expectedRowVersion"] != 3.0 || in["enabled"] != true {
				t.Error(in)
			}
		case "PATCH /logical-documents/bulk/availability":
			doc := in["documents"].([]any)[0].(object)
			if in["enabled"] != true || doc["documentId"] != document || doc["expectedRowVersion"] != 3.0 {
				t.Error(in)
			}
			out = object{"total": 2, "items": []object{logical, {"documentId": "missing", "status": "not_found", "secret": "ignore"}}}
		case "POST /documents/bulk/reindex":
			if in["all"] == true {
				if r.Header.Get("Idempotency-Key") != "" {
					t.Error("key forwarded")
				}
			} else if in["documentIds"].([]any)[0] != document || r.Header.Get("Idempotency-Key") != "reindex-key" {
				t.Error(in)
			}
			out = object{"bulkJobId": "job", "total": 1, "items": []object{{"documentId": document, "status": "queued"}}}
		default:
			t.Error(r.Method, r.URL)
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
	fields := base + "/metadata"
	reindex := base + "/documents/reindex"
	for _, v := range []object{{}, {"all": false}, {"documentIds": []string{}}, {"all": true, "document_ids": []string{document}}} {
		d.spaceRequest(datasetKey, "POST", reindex, v, "", 400)
	}
	d.spaceRequest(datasetKey, "POST", reindex, object{"all": true}, "short", 400)
	d.spaceRequest("", "DELETE", fields+"/"+field, nil, "", 400)
	d.spaceRequest("", "POST", fields, object{"type": "text", "name": "x"}, "", 400)
	d.spaceRequest("", "PATCH", base+"/logical-documents", object{"documents": []any{}, "enabled": true}, "", 400)
	if requests.Load() != 0 {
		t.Fatal("invalid update sent")
	}
	d.spaceRequest("", "POST", fields, object{"name": "topic", "type": "string"}, "", 201)
	if row := d.spaceRequest("", "GET", fields, nil, "", 200)["data"].([]any)[0].(object); row["row_version"] != 1.0 {
		t.Fatal(row)
	}
	d.spaceRequest("", "PATCH", fields+"/"+field, object{"name": "topic", "expected_row_version": 0}, "", 200)
	for _, token := range []string{"", datasetKey} {
		edit := object{"expected_row_version": 3, "patch": object{"newKey": "a", "clearKey": nil}}
		d.spaceRequest(token, "PATCH", base+"/documents/"+document, edit, "", 200)
	}
	avail := base + "/logical-documents"
	d.spaceRequest("", "PATCH", avail+"/"+document, object{"expectedRowVersion": 3, "enabled": true}, "", 200)
	bulk := object{"enabled": true, "documents": []object{{"document_id": document, "expected_row_version": 3}, {"documentId": "missing", "expectedRowVersion": 1}}}
	rows := d.spaceRequest("", "PATCH", avail, bulk, "", 200)["items"].([]any)
	if rows[0].(object)["row_version"] != 4.0 || rows[1].(object)["document_id"] != "missing" || len(rows[1].(object)) != 2 {
		t.Fatal(rows)
	}
	if result := d.spaceRequest("", "DELETE", fields+"/"+field+"?expectedRowVersion=1", nil, "", 200); result["deleted"] != true {
		t.Fatal(result)
	}
	d.spaceRequest("", "POST", reindex, object{"all": true}, "ignore-me", 200)
	d.spaceRequest(datasetKey, "POST", reindex, object{"all": true}, "", 202)
	if got := d.spaceRequest(datasetKey, "POST", reindex, object{"document_ids": []string{document}}, "reindex-key", 202); got["bulk_job_id"] != "job" {
		t.Fatal(got)
	}
}
