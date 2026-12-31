package acceptance_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeFSCreateJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	const route = "knowledge-fs/spaces"
	const at = "2026-11-10T21:00:00Z"
	remote, source, run := uuid.NewString(), uuid.NewString(), uuid.NewString()
	path := "/knowledge-spaces/" + remote
	var starts, creates, updates, policies atomic.Int32
	var ready atomic.Bool
	var requestID atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.Header.Get("X-Trace-Id") == "" {
			t.Error("unsigned request")
		}
		var body object
		if r.ContentLength > 0 && json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("malformed request")
		}
		send := func(v object) { _ = json.NewEncoder(w).Encode(v) }
		detail := object{"id": source, "name": "Wiki", "type": "web", "uri": "https://source.test/", "metadata": object{"clientRequestId": requestID.Load(), "preview": true}, "permissionScope": []string{}, "knowledgeSpaceId": remote, "version": 2, "status": "disabled", "createdAt": at, "updatedAt": at}
		workflow := object{"id": run, "sourceId": source, "knowledgeSpaceId": remote, "state": "queued", "kind": "crawl", "checkpoint": "initial", "executionAttempts": 0, "maxExecutionAttempts": 3, "progressCompleted": 0, "progressFailed": 0, "progressSkipped": 0, "createdAt": at, "updatedAt": at}
		switch r.Method + " " + r.URL.Path {
		case "POST /internal/knowledge-spaces/provision":
			creates.Add(1)
			if body["name"] != "Wiki" || body["slug"] != "wiki" || len(body) != 3 {
				t.Error(body)
			}
			w.WriteHeader(201)
			send(object{"tenantId": d.Tenant, "id": remote, "slug": "wiki", "revision": 1})
		case "GET /knowledge-spaces":
			send(object{"items": []any{}})
		case "GET " + path + "/sources":
			send(object{"items": []any{detail}})
		case "POST " + path + "/sources/" + source + "/crawl-import":
			if r.Header.Get("Idempotency-Key") != requestID.Load().(string)+":crawl-import" {
				t.Error("missing request binding")
			}
			starts.Add(1)
			send(workflow)
		case "GET " + path + "/source-workflows/" + run:
			if ready.Load() {
				workflow["state"] = "completed"
			}
			send(workflow)
		case "GET " + path + "/sources/" + source:
			send(detail)
		case "PATCH " + path + "/sources/" + source:
			if body["expectedVersion"] != float64(2) || body["status"] != "active" || body["metadata"].(object)["preview"] != false {
				t.Error(body)
			}
			updates.Add(1)
			detail["version"], detail["status"], detail["metadata"] = 3, "active", body["metadata"]
			send(detail)
		case "GET " + path + "/sources/" + source + "/sync-policy":
			w.WriteHeader(404)
			send(object{})
		case "PUT " + path + "/sources/" + source + "/sync-policy":
			if body["expectedRevision"] != float64(0) || body["expectedSourceVersion"] != float64(3) || body["mode"] != "manual" || body["enabled"] != false {
				t.Error(body)
			}
			policies.Add(1)
			send(object{"id": "policy", "sourceId": source, "knowledgeSpaceId": remote, "createdAt": at, "updatedAt": at, "mode": "manual", "enabled": false, "revision": 1, "expectedSourceVersion": 3})
		default:
			t.Error(r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	d.enableSpaces(server.URL, spaceKey(t))
	d.enableLifecycle()
	stopAPI := d.start("api")
	d.Login()
	d.cutoverSpaces(db)
	input := object{"name": "Wiki", "slug": "wiki", "idempotency_key": "create-request", "initial_source": object{"kind": "website_crawl", "name": "Site", "provider": "firecrawl", "root_url": "https://source.test", "crawl_options": object{}, "selection": []object{{"source_url": "https://source.test/p"}}, "sync_policy": "manual"}}
	if code := d.JSON("POST", route, object{"name": "bad", "slug": "bad", "visibility": "partial_members"}, 400)["code"]; code != "knowledge_fs_invalid_request" {
		t.Fatal(code)
	}
	created := d.JSON("POST", route, input, 202)
	if len(created) != 4 || created["model_setup_required"] != true || created["state"] != "provisioning" || uuid.Validate(created["control_space_id"].(string)) != nil {
		t.Fatal(created)
	}
	requestID.Store("initial-website-source:" + created["operation_id"].(string))
	if again := d.JSON("POST", route, input, 202); !maps.Equal(created, again) {
		t.Fatal(again)
	}
	stopAPI()
	d.start("api")
	changed := maps.Clone(input)
	changed["initial_source"] = maps.Clone(input["initial_source"].(object))
	changed["initial_source"].(object)["name"] = "changed"
	d.JSON("POST", route, changed, 409)
	wait := func(state string) {
		t.Helper()
		d.await("initial source "+state, func() bool {
			var ok bool
			if err := db.QueryRow(t.Context(), `SELECT j.state=$2 AND j.workflow_id=$3 AND j.lease IS NULL AND c.state='active' AND c.knowledge_space_id=$4 AND (j.payload IS NULL)=($2='completed')
 FROM go_knowledge_fs_initial_sources j JOIN knowledge_fs_control_spaces c ON c.id=j.control_space_id WHERE j.operation_id=$1`, created["operation_id"], state, run, remote).Scan(&ok); err != nil {
				t.Fatal(err)
			}
			return ok
		})
	}
	stop := d.start("worker")
	wait("queued")
	stop()
	ready.Store(true)
	stop = d.start("worker")
	wait("completed")
	stop()
	if again := d.JSON("POST", route, input, 202); again["state"] != "active" || again["operation_id"] != created["operation_id"] {
		t.Fatal(again)
	}
	if creates.Load() != 1 || starts.Load() != 1 || updates.Load() != 1 || policies.Load() != 1 {
		t.Fatal(creates.Load(), starts.Load(), updates.Load(), policies.Load())
	}
}

// spec: knowledge-spaces/members-that-cannot-be-accepted
// spec: knowledge-spaces/replay-with-different-access
// spec: knowledge-spaces/creator-is-the-owner
// spec: knowledge-spaces/access-channels-of-a-new-knowledge-base
// spec: knowledge-spaces/selected-members-become-viewers-with-the-creation
func TestKnowledgeSpaceCreationAccess(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.enableLifecycle()
	d.start("api")
	d.Login()
	d.cutoverSpaces(db)
	const root = "knowledge-fs/spaces"
	first, second := uuid.NewString(), uuid.NewString()
	for _, id := range []string{first, second} {
		pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status) VALUES($1,'Member',$2,'active')`, id, id+"@example.test")
		pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')`, d.Tenant, id)
	}
	viewer := func(id string) object { return object{"account_id": id, "role": "viewer"} }
	selected := object{"name": "Team", "slug": "team", "idempotency_key": "shared", "visibility": "partial_members"}
	tooMany := make([]object, 1001)
	for i := range tooMany {
		tooMany[i] = viewer(uuid.NewString())
	}
	for _, rows := range [][]object{{viewer(uuid.NewString())}, tooMany} {
		selected["members"] = rows
		d.JSON("POST", root, selected, 400)
	}
	var count int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM knowledge_fs_control_spaces WHERE tenant_id=$1", d.Tenant).Scan(&count); err != nil || count != 0 {
		t.Fatal("invalid members created a space", count, err)
	}
	selected["members"] = []object{viewer(first), viewer(second)}
	shared := d.JSON("POST", root, selected, 202)["control_space_id"].(string)
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_fs_control_space_permissions
 WHERE control_space_id=$1 AND status='active' AND role='viewer' AND account_id IN ($2,$3)`, shared, first, second).Scan(&count); err != nil || count != 2 {
		t.Fatal("selected members did not receive viewer access on creation", count, err)
	}
	private := object{"name": "Personal", "slug": "personal", "idempotency_key": "private", "visibility": "only_me"}
	own := d.JSON("POST", root, private, 202)["control_space_id"].(string)
	private["visibility"], private["members"] = "partial_members", selected["members"]
	d.JSON("POST", root, private, 409)
	for id, expected := range map[string]string{own: "only_me", shared: "partial_members"} {
		row := d.JSON("GET", root+"/"+id, nil, 200)
		if row["visibility"] != expected || row["owner_account_id"] != d.Account || len(row["permission_keys"].([]any)) != 6 {
			t.Fatal("unexpected creator permissions", row)
		}
		access := d.JSON("GET", root+"/"+id+"/external-access", nil, 200)
		if access["service_api_enabled"] != true || access["workflow_enabled"] != true || access["personal_agent_enabled"] != true {
			t.Fatal("unexpected initial external access", access)
		}
	}
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_fs_control_space_permissions
 WHERE control_space_id=$1 AND account_id<>$2`, own, d.Account).Scan(&count); err != nil || count != 0 {
		t.Fatal("replay changed private membership", count, err)
	}
}
