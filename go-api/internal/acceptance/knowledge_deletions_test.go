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

func TestKnowledgeDurableDeletions(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	jobID, batchID, doc := uuid.NewString(), uuid.NewString(), uuid.NewString()
	const at = "2026-05-01T08:00:00Z"
	const idem = "durable-removal"
	const internal = "https://engine.invalid/internal"
	job := object{"id": jobID, "knowledgeSpaceId": remote, "checkpoint": "requested", "runState": "queued", "targetId": doc, "targetType": "document", "createdAt": at, "updatedAt": at}
	accepted := object{"documentId": doc, "job": job, "statusUrl": internal}
	batch := object{"batchId": batchID, "statusUrl": internal, "items": []object{accepted}, "total": 2, "results": []object{{"status": "accepted", "job": job, "statusUrl": internal, "documentId": doc}, {"status": "rejected", "documentId": "other", "statusUrl": internal}}}
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		path, scoped := strings.CutPrefix(r.URL.Path, "/knowledge-spaces/"+remote)
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || !scoped && r.URL.Query().Get("knowledgeSpaceId") != remote {
			t.Error(r.URL)
		}
		key := r.Header.Get("Idempotency-Key")
		if r.Method == "GET" && key != "" || r.Method != "GET" && key != idem {
			t.Error("key", key)
		}
		w.Header().Set("Content-Type", "application/json")
		var out any
		switch r.Method + " " + path {
		case "DELETE /sources/" + doc, "DELETE /documents/" + doc, "DELETE /logical-documents/" + doc, "DELETE /documents/bulk", "DELETE /logical-documents/bulk":
			var in object
			if json.NewDecoder(r.Body).Decode(&in) != nil {
				t.Error("payload")
				return
			}
			out = accepted
			if strings.HasSuffix(path, "/bulk") {
				in = in["documents"].([]any)[0].(object)
				if in["documentId"] != doc {
					t.Error(in)
				}
				out = batch
			}
			if strings.HasPrefix(path, "/sources/") && r.URL.Query().Get("documents") != "keep" {
				t.Error(r.URL)
			}
			if in["expectedRevision"] == 3.0 {
				w.WriteHeader(409)
				out = object{"code": "conflict"}
				break
			}
			if in["expectedRevision"] != 2.0 {
				t.Error(in)
			}
			w.WriteHeader(202)
		case "GET /deletion-batches/" + batchID:
			out = batch
		case "GET /deletion-batches/foreign":
			out = object{"total": 1, "items": []object{}, "results": []object{{"documentId": doc, "status": "accepted", "job": object{"id": jobID, "knowledgeSpaceId": uuid.NewString(), "checkpoint": "requested", "runState": "queued", "targetId": doc, "targetType": "document", "createdAt": at, "updatedAt": at}}}}
		case "GET /deletion-jobs/" + jobID, "POST /deletion-jobs/" + jobID + "/retry":
			out = job
		default:
			t.Error(r.Method, r.URL)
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
	single := object{"expected_revision": 2}
	many := object{"documents": []object{{"document_id": doc, "expectedRevision": 2}}}
	for _, token := range []string{"", datasetKey} {
		d.spaceRequest(token, "DELETE", base+"/sources/"+doc, single, "", 400)
		d.spaceRequest(token, "DELETE", base+"/sources/"+doc+"?documents=drop", single, idem, 400)
		d.spaceRequest(token, "DELETE", base+"/documents/"+doc, object{"expectedRevision": 0}, idem, 400)
		d.spaceRequest(token, "DELETE", base+"/documents/bulk", object{"documents": []any{}}, idem, 400)
	}
	if requests.Load() != 0 {
		t.Fatal("invalid deletion was sent")
	}
	jobRoute, batchRoute := v1+"/deletion-jobs/"+jobID, v1+"/deletion-batches/"+batchID
	for _, path := range []string{"/documents/" + doc, "/logical-documents/" + doc, "/sources/" + doc + "?documents=keep"} {
		if row := d.spaceRequest("", "DELETE", base+path, single, idem, 202); row["status_url"] != internal {
			t.Fatal(row)
		}
		b, h := d.service(datasetKey, "DELETE", v1+path, single, 202, map[string]string{"Idempotency-Key": idem})
		var row object
		if json.Unmarshal(b, &row) != nil || h.Get("Location") != d.URL+jobRoute || row["status_url"] != h.Get("Location") {
			t.Fatal(row, h)
		}
	}
	for _, path := range []string{"/documents/bulk", "/logical-documents/bulk"} {
		row := d.spaceRequest("", "DELETE", base+path, many, idem, 202)
		if row["batch_id"] != batchID {
			t.Fatal(row)
		}
	}
	b, h := d.service(datasetKey, "DELETE", v1+"/documents/bulk", many, 202, map[string]string{"Idempotency-Key": idem})
	if h.Get("Location") != d.URL+batchRoute {
		t.Fatal(h)
	}
	again, _ := d.service(datasetKey, "GET", batchRoute, nil, 200)
	for _, body := range [][]byte{b, again} {
		var got object
		if json.Unmarshal(body, &got) != nil || got["status_url"] != d.URL+batchRoute || strings.Contains(string(body), internal) {
			t.Fatal(string(body))
		}
		results := got["results"].([]any)
		if results[0].(object)["status_url"] != d.URL+jobRoute || results[1].(object)["status_url"] != nil || got["items"].([]any)[0].(object)["status_url"] != d.URL+jobRoute {
			t.Fatal(got)
		}
	}
	d.service(datasetKey, "GET", jobRoute, nil, 200)
	d.service(datasetKey, "POST", jobRoute+"/retry", nil, 400)
	d.service(datasetKey, "POST", jobRoute+"/retry", nil, 200, map[string]string{"Idempotency-Key": idem})
	d.spaceRequest(datasetKey, "DELETE", base+"/documents/"+doc, object{"expectedRevision": 3}, idem, 409)
	d.service(datasetKey, "GET", v1+"/deletion-batches/foreign", nil, 502)
}
