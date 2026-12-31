package acceptance_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// spec: knowledge-space-settings/a-member-is-removed
// spec: knowledge-space-settings/a-member-s-role-is-lowered
// spec: knowledge-space-settings/visibility-is-narrowed-to-the-owner-and-widened-again
// spec: knowledge-spaces/a-private-knowledge-base-is-hidden-from-other-members
// spec: knowledge-spaces/actions-granted-by-each-role
// spec: knowledge-spaces/viewer-attempts-a-write
// spec: knowledge-spaces/member-without-a-role-in-a-team-visible-knowledge-base
// spec: knowledge-spaces/earlier-selection-under-only-me
// spec: knowledge-spaces/non-member-probes-a-knowledge-base-by-id
// spec: knowledge-spaces/listing-after-deletion-was-confirmed
// spec: knowledge-spaces/api-key-scoped-only-to-the-deleted-knowledge-base
// spec: knowledge-spaces/a-member-without-delete-permission-calls-the-api
// spec: knowledge-space-settings/editor-tries-to-change-access-through-the-api
// spec: knowledge-space-settings/a-member-is-added-beside-an-existing-editor
// spec: knowledge-space-settings/a-non-member-account-is-submitted
// spec: knowledge-space-settings/too-many-members-in-one-request
func TestKnowledgeSpaceOpenSessions(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	remote := uuid.NewString()
	summaries := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/knowledge-spaces/product-summaries/batch" {
			t.Error(r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(object{"items": []object{{"knowledgeSpaceId": remote, "name": "Shared", "slug": "shared", "revision": 1}}})
	}))
	defer summaries.Close()
	d.enableSpaces(summaries.URL, spaceKey(t))
	d.start("api")
	d.Login()
	control := uuid.NewString()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	const root = "knowledge-fs/spaces"
	path := root + "/" + control
	// Each member keeps their original cookies through every role change.
	signIn := func(email string) *consoletest.Console {
		t.Helper()
		id := uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,normalized_email,password,password_salt,status,initialized_at)
 SELECT $1,'Member',$2,$2,password,password_salt,'active',now() FROM accounts WHERE id=$3`, id, email, d.Account)
		pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role,current) VALUES($1,$2,'normal',true)`, d.Tenant, id)
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		member := &consoletest.Console{T: t, URL: d.URL, Account: id, Client: &http.Client{Jar: jar, Timeout: d.Client.Timeout, Transport: d.Client.Transport}}
		member.JSON("POST", "login", object{"email": email, "password": base64.StdEncoding.EncodeToString([]byte("Pass123456!"))}, 200)
		return member
	}
	a := signIn("a@example.test")
	b := signIn("b@example.test")
	owner := []any{"knowledge_space_read", "knowledge_space_edit", "knowledge_space_delete", "knowledge_space_access_config", "knowledge_space_document_write", "knowledge_space_query"}
	editor := []any{"knowledge_space_read", "knowledge_space_edit", "knowledge_space_document_write", "knowledge_space_query"}
	viewer := []any{"knowledge_space_read", "knowledge_space_query"}
	check := func(c *consoletest.Console, permissions []any) {
		t.Helper()
		items := c.JSON("GET", root, nil, 200)["data"].([]any)
		if permissions == nil {
			if len(items) != 0 || c.JSON("GET", path, nil, 404)["code"] != "knowledge_fs_space_not_found" {
				t.Fatal("private space disclosed", items)
			}
			return
		}
		if len(items) != 1 || items[0].(object)["control_space_id"] != control {
			t.Fatal("missing space", items)
		}
		for _, row := range []object{items[0].(object), c.JSON("GET", path, nil, 200)} {
			if !reflect.DeepEqual(row["permission_keys"], permissions) {
				t.Fatal(row["permission_keys"], permissions)
			}
		}
	}
	setVisibility := func(v string) {
		t.Helper()
		d.JSON("PATCH", path, object{"visibility": v}, 200)
		check(d.Console, owner)
	}
	change := func(role string) {
		t.Helper()
		rows := []object{{"account_id": b.Account, "role": "viewer"}}
		if role != "" {
			rows = append(rows, object{"account_id": a.Account, "role": role})
		}
		d.JSON("PUT", path+"/members", object{"members": rows}, 200)
	}
	check(d.Console, owner)
	d.JSON("PUT", path+"/members", object{"members": []object{{"account_id": a.Account, "role": "editor"}}}, 200)
	check(a, nil)
	setVisibility("partial_members")
	check(a, editor)
	check(b, nil)
	change("editor")
	check(a, editor)
	check(b, viewer)

	a.JSON("DELETE", path, nil, 403)
	a.JSON("PUT", path+"/members", object{"members": []object{}}, 403)
	policy := d.JSON("GET", path+"/external-access", nil, 200)
	a.JSON("PUT", path+"/external-access", object{"agent_enabled": false, "workflow_enabled": false, "service_api_enabled": false, "personal_agent_enabled": false}, 403)
	if got := d.JSON("GET", path+"/external-access", nil, 200); !reflect.DeepEqual(got, policy) {
		t.Fatal("editor changed the access policy")
	}
	invalid := make([]object, 1001)
	for i := range invalid {
		invalid[i] = object{"account_id": uuid.NewString(), "role": "viewer"}
	}
	for _, rows := range [][]object{invalid[:1], invalid} {
		d.JSON("PUT", path+"/members", object{"members": rows}, 400)
		check(a, editor)
		check(b, viewer)
	}
	a.JSON("PATCH", path, object{"icon_background": "#ABCDEF"}, 200)
	setVisibility("only_me")
	check(a, nil)
	check(b, nil)
	setVisibility("partial_members")
	check(a, editor)
	check(b, viewer)
	change("viewer")
	check(a, viewer)
	a.JSON("PATCH", path, object{"icon_background": "#010203"}, 403)
	if got := d.JSON("GET", path, nil, 200)["technical_summary"].(object)["icon_background"]; got != "#ABCDEF" {
		t.Fatal("viewer changed space settings", got)
	}
	change("")
	check(a, nil)
	check(b, viewer)
	setVisibility("all_team_members")
	check(a, viewer)
	a.JSON("PATCH", path, object{"icon_background": "#010203"}, 403)

	d.JSON("PUT", path+"/external-access", object{"agent_enabled": false, "workflow_enabled": true, "service_api_enabled": true, "personal_agent_enabled": true}, 200)
	token := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	admission := "spaces/" + control + "/queries/admission"
	d.spaceRequest(token, "POST", admission, object{"query": "test"}, "", 200)
	d.JSON("DELETE", path, nil, 204)
	// 1.21.1 hides the entry immediately. An authorized detail read still
	// reports the lifecycle state until the cleanup worker removes the row.
	for _, c := range []*consoletest.Console{d.Console, a, b} {
		if page := c.JSON("GET", root, nil, 200); len(page["data"].([]any)) != 0 {
			t.Fatal("deleted space still listed", page)
		}
		if state := c.JSON("GET", path, nil, 200)["state"]; state != "deleting" {
			t.Fatal("unexpected deletion state", state)
		}
	}
	d.spaceRequest(token, "POST", admission, object{"query": "test"}, "", 401)
}

// spec: knowledge-spaces/role-based-access-control-removes-the-edit-permission
// spec: knowledge-spaces/permission-service-is-unreachable
func TestKnowledgeSpaceRBAC(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	stop := d.start("api")
	d.Login()
	stop()
	control := uuid.NewString()
	d.seedSpace(db, control, uuid.NewString())
	d.cutoverSpaces(db)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET owner_account_id=gen_random_uuid(), visibility='partial_members' WHERE id=$1`, control)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_control_space_permissions(id,tenant_id,control_space_id,account_id,role,status)
 VALUES(gen_random_uuid(),$1,$2,$3,'editor','active')`, d.Tenant, control, d.Account)

	var readOnly, offline atomic.Bool
	ee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/info":
			_ = json.NewEncoder(w).Encode(object{"License": object{"status": "active"}, "EnableEmailPasswordLogin": true})
		case "POST /inner/api/rbac/knowledge-fs/permission-keys/batch":
			var body map[string][]string
			if r.Header.Get("X-Inner-Tenant-Id") != d.Tenant || r.Header.Get("X-Inner-Account-Id") != d.Account ||
				json.NewDecoder(r.Body).Decode(&body) != nil || !reflect.DeepEqual(body["control_space_ids"], []string{control}) {
				t.Error("wrong RBAC scope", body)
				http.Error(w, "invalid", 400)
				return
			}
			if offline.Load() {
				http.Error(w, "offline", http.StatusServiceUnavailable)
				return
			}
			keys := []string{"dataset_readonly"}
			if !readOnly.Load() {
				keys = append(keys, "dataset_edit")
			}
			_ = json.NewEncoder(w).Encode(object{"permissions": object{control: keys}})
		default:
			t.Error(r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ee.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL="+ee.URL,
		"ENTERPRISE_API_SECRET_KEY=test-enterprise", "RBAC_ENABLED=true", "ENTERPRISE_RBAC_API_URL="+ee.URL)
	d.start("api")
	d.SignIn()
	const root = "knowledge-fs/spaces"
	path := root + "/" + control
	d.JSON("PATCH", path, object{"icon_background": "#123456"}, 200)
	readOnly.Store(true)
	items := d.JSON("GET", root, nil, 200)["data"].([]any)
	if len(items) != 1 {
		t.Fatal(items)
	}
	for _, row := range []object{items[0].(object), d.JSON("GET", path, nil, 200)} {
		if row["control_space_id"] != control || !reflect.DeepEqual(row["permission_keys"], []any{"knowledge_space_read"}) {
			t.Fatal("read-only RBAC did not restrict editor", row)
		}
	}
	d.JSON("PATCH", path, object{"icon_background": "#654321"}, 403)
	offline.Store(true)
	for _, url := range []string{root, path} {
		if got := d.JSON("GET", url, nil, 503); got["code"] != "knowledge_fs_operation_unavailable" || got["data"] != nil || got["control_space_id"] != nil {
			t.Fatal("permission outage disclosed a space", got)
		}
	}
}
