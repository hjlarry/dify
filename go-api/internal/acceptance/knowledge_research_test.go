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

func TestKnowledgeResearchTasks(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	task, own := uuid.NewString(), uuid.NewString()
	var calls atomic.Int32
	var mismatch atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error("unsigned")
		}
		p := r.URL.Path
		q := r.URL.Query()
		if strings.HasPrefix(p, "/research-tasks/"+task) && q.Get("knowledgeSpaceId") != remote {
			t.Error("missing space", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		row := object{"id": task, "knowledgeSpaceId": remote, "stage": "queued", "query": "question", "createdAt": 1.25, "updatedAt": 1.25, "cost": object{}, "metadata": object{"FreeForm": true}, "queryImages": []any{object{"uploadFileId": own}}}
		id := task
		if mismatch.Load() {
			id = "another"
			row["id"] = id
		}
		var out any = row
		switch p {
		case "/research-tasks", "/research-tasks/plan":
			var req object
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil || req["knowledgeSpaceId"] != remote || req["topK"] != 3.0 {
				t.Error("payload", req)
			}
			if p == "/research-tasks/plan" {
				out = object{"knowledgeSpaceId": remote, "query": "question", "budget": object{"exceedsBudget": false}, "estimates": object{}, "steps": []any{}, "strategyVersion": "research-dry-run-planner-v1", "retrievalPlan": object{"denseTopK": 5, "ftsTopK": 4, "fusionLimit": 10, "queryLanguage": "latin", "requestedMode": "deep", "rerankCandidateLimit": 5, "resolvedMode": "deep", "strategyVersion": "first", "topK": 3}}
			} else {
				if req["metadata"] == nil || req["queryImages"].([]any)[0].(object)["uploadFileId"] == "" {
					t.Error(req)
				}
				if (req["query"] == "service") != (r.Header.Get("Idempotency-Key") == "research-request") {
					t.Error("idempotency", req)
				}
			}
		case "/knowledge-spaces/" + remote + "/research-tasks":
			if q.Get("cursor") != "next" {
				t.Error(q)
			}
			out = object{"items": []any{row}, "nextCursor": "last"}
		case "/research-tasks/" + task:
			if r.Method == "DELETE" {
				row["stage"] = "canceled"
			} else if r.Method != "GET" {
				t.Error(r.Method)
			}
		case "/research-tasks/" + task + "/partials":
			if q.Get("limit") != "25" {
				t.Error(q)
			}
			out = object{"items": []any{object{"sequence": 1, "researchTaskJobId": id, "knowledgeSpaceId": remote, "evidenceBundle": object{"keyName": 1}}}}
		case "/research-tasks/" + task + "/resume":
			if r.Method != "POST" {
				t.Error(r.Method)
			}
			row["stage"] = "planning"
		default:
			t.Error(p)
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
	path := base + "/research-tasks"
	item := path + "/" + task
	pgtest.Exec(t, db, `INSERT INTO upload_files(id,tenant_id,created_by_role,created_by,storage_type,key,name,size,extension,mime_type)
 VALUES($1,$2,'account',$3,'local','img','pic.png',7,'png','image/png')`, own, d.Tenant, d.Account)
	upload := func() string {
		return d.queryImageUpload(datasetKey, v1+"/query-images", "x.gif", "image/gif", []byte("GIF89a"), 201)["upload_file_id"].(string)
	}
	file := upload()
	other := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	image := func(id string) object { return object{"upload_file_id": id} }
	query := func(id string) object { return object{"query_images": []any{image(id)}, "topK": 3} }
	used := func(id string, want bool) {
		t.Helper()
		var got bool
		if err := db.QueryRow(t.Context(), `SELECT used AND used_by=created_by AND used_at IS NOT NULL FROM upload_files WHERE id=$1`, id).Scan(&got); err != nil || got != want {
			t.Fatal("image usage", err, got, want)
		}
	}
	for _, bad := range []object{{}, {"query": "  "}, {"query": "x", "topK": 0}, {"query": "x", "limits": object{"timeoutMs": 0}}, {"query": strings.Repeat("中", 5462)}, {"queryImages": []any{image(file), image(file)}}, {"query": "x", "knowledgeSpaceId": remote}} {
		d.spaceRequest(datasetKey, "POST", path, bad, "", 400)
	}
	d.spaceRequest("", "POST", path, query(file), "", 404)
	d.spaceRequest(datasetKey, "POST", path, object{"queryImages": []any{image(file), image(own)}}, "", 422)
	got := d.spaceRequest(other, "POST", path, query(file), "", 422)
	if got["violations"].([]any)[0].(object)["type"] != "QUERY_IMAGE_NOT_FOUND" {
		t.Fatal(got)
	}
	used(file, false)
	if calls.Load() != 0 {
		t.Fatal(calls.Load())
	}

	for _, key := range []string{"", datasetKey} {
		id, kind := own, "console"
		if key != "" {
			id, kind = file, "service"
		}
		data := query(id)
		plan := d.spaceRequest(key, "POST", path+"/plan", data, "", 200)
		if plan["retrieval_plan"].(object)["top_k"] != 3.0 {
			t.Fatal(plan)
		}
		used(id, key != "")
		data["query"] = kind
		result := d.spaceRequest(key, "POST", path, data, "research-request", 202)
		used(id, true)
		if result["metadata"].(object)["FreeForm"] != true || result["id"] != task {
			t.Fatal(result)
		}
		page := d.spaceRequest(key, "GET", path+"?cursor=next", nil, "", 200)
		row := page["data"].([]any)[0].(object)
		if page["next_cursor"] != "last" || (row["query_images"].([]any)[0].(object)["name"] == "pic.png") != (key == "") {
			t.Fatal(page)
		}
		if d.spaceRequest(key, "GET", item, nil, "", 200)["id"] != task {
			t.Fatal(task)
		}
		if d.spaceRequest(key, "GET", item+"/partials", nil, "", 200)["data"].([]any)[0].(object)["research_task_job_id"] != task {
			t.Fatal(task)
		}
		if d.spaceRequest(key, "DELETE", item, nil, "", 200)["stage"] != "canceled" {
			t.Fatal(task)
		}
	}
	if d.spaceRequest(datasetKey, "POST", item+"/resume", nil, "", 200)["stage"] != "planning" {
		t.Fatal(task)
	}
	mismatch.Store(true)
	d.spaceRequest(datasetKey, "GET", item, nil, "", 502)
	d.spaceRequest("", "GET", item+"/partials", nil, "", 503)
}
