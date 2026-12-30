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

func TestKnowledgeSpaceTasks(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	id := uuid.NewString()
	ids := id + "," + uuid.NewString()
	const at = "2026-05-01T08:00:00Z"
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		path, ok := strings.CutPrefix(r.URL.Path, "/knowledge-spaces/"+remote+"/background-tasks")
		if !ok || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.Header.Get("Idempotency-Key") != "" {
			t.Error(r.URL)
		}
		task := object{"canCancel": false, "canRetry": true, "createdAt": at, "updatedAt": at, "id": id, "knowledgeSpaceId": remote, "operation": "document_processing", "state": "failed", "taskKind": "document", "progressCompleted": 1, "progressFailed": 1, "progressTotal": 2, "progressPercent": 100}
		out := task
		switch r.Method + " " + path {
		case "GET ":
			q := r.URL.Query()
			if q.Get("taskIds") != ids || q.Get("limit") != "50" || len(q) != 2 {
				t.Error(r.URL)
			}
			out = object{"data": []object{task}, "nextCursor": "next"}
		case "POST /document/" + id + "/retry":
			task["state"] = "queued"
		case "POST /source/" + id + "/cancel":
			task["taskKind"], task["state"], task["operation"] = "source", "canceled", "source_sync"
		default:
			t.Error(r.Method, r.URL)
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
	path := base + "/background-tasks"
	for _, token := range []string{"", datasetKey} {
		d.spaceRequest(token, "GET", path+"?task_ids=bad", nil, "", 400)
		d.spaceRequest(token, "GET", path+"?taskIds="+ids, nil, "", 400)
	}
	d.spaceRequest("", "POST", path+"/unknown/"+id+"/retry", nil, "", 400)
	if requests.Load() != 0 {
		t.Fatal("forwarded invalid task lookup")
	}
	for _, token := range []string{"", datasetKey} {
		got := d.spaceRequest(token, "GET", path+"?task_ids="+ids, nil, "", 200)
		item := got["data"].([]any)[0].(object)
		if got["next_cursor"] != "next" || item["can_retry"] != true || item["progress_failed"] != 1.0 || item["id"] != id {
			t.Fatal(got)
		}
	}
	if row := d.spaceRequest("", "POST", path+"/document/"+id+"/retry", nil, "ignore-key", 200); row["state"] != "queued" {
		t.Fatal(row)
	}
	if row := d.spaceRequest("", "POST", path+"/source/"+id+"/cancel", nil, "", 200); row["state"] != "canceled" {
		t.Fatal(row)
	}
}
