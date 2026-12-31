package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentRBACMigration(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, other, owner, creator, backing := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	fresh, missing, known, legacy, archived := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES ($1,'one'),($2,'two')`, tenant, other)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES ($1,$2,'owner'),($1,$3,'normal')`, tenant, owner, creator)
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,status,created_by,backing_app_id) VALUES
 ($1,$2,'fresh','','','roster','agent_app','active',$3,$4),($5,$2,'missing','','','roster','agent_app','active',$3,NULL),
 ($6,$2,'known','','','roster','agent_app','active',$3,NULL),($7,$2,'legacy','','','roster','agent_app','active',NULL,NULL),
 ($8,$2,'archived','','','roster','agent_app','archived',$3,NULL)`, fresh, tenant, creator, backing, missing, known, legacy, archived)
	var mu sync.Mutex
	configured := map[string]bool{known: true}
	var writes []string
	fail := true
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		agent := q.Get("agent_id")
		caller := r.Header.Get("X-Inner-Account-Id")
		workspace := r.Header.Get("X-Inner-Tenant-Id")
		if workspace != tenant && workspace != other {
			t.Error("unknown workspace")
		}
		if agent != "" && ((agent == legacy && caller != owner) || (agent != legacy && caller != creator)) {
			t.Error("incorrect actor", caller)
		}
		if workspace == other && r.URL.Path != "/inner/api/rbac/migrations/agent-manage-roles" {
			t.Error("agents in empty workspace")
		}
		send := func(v object) {
			t.Helper()
			if err := json.NewEncoder(w).Encode(v); err != nil {
				t.Error(err)
			}
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /inner/api/rbac/migrations/agent-manage-roles":
			var in map[string]bool
			if json.NewDecoder(r.Body).Decode(&in) != nil || caller != "" {
				t.Error("bad role request")
			}
			roles := []object{{"role_id": "skip", "skipped": "policy_row_missing"}, {"role_id": "custom", "role_name": "editor", "added_keys": []string{"agent.create"}, "removed_keys": []string{"agent.manage"}, "bound_policies": []string{"agent.full_access"}}}
			send(object{"roles": roles, "role_templates": []object{{"role_id": "template"}}})
		case "POST /inner/api/rbac/migrations/agent-access-state":
			var batch map[string][]string
			if json.NewDecoder(r.Body).Decode(&batch) != nil || caller != "" || len(batch["agent_ids"]) > 2 {
				t.Error("state page")
			}
			ids := []string{}
			for _, id := range batch["agent_ids"] {
				if id == archived {
					t.Error("archived")
				}
				if configured[id] {
					ids = append(ids, id)
				}
			}
			send(object{"configured_agent_ids": ids})
		case "GET /inner/api/rbac/agents/whitelist":
			if configured[agent] {
				t.Error("initialized")
			}
			if agent == missing {
				send(object{})
				return
			}
			send(object{"scope": "specific"})
		case "GET /inner/api/rbac/apps/whitelist":
			if q.Get("app_id") != backing || caller != creator {
				t.Error("backing app")
			}
			send(object{"scope": "specific", "account_ids": []string{"b", "a", "b"}})
		case "POST /inner/api/rbac/members/rbac-roles/batch":
			send(object{owner: []object{{"id": "o", "name": "owner", "is_builtin": true, "category": "global_system_default", "role_tag": "owner"}}, creator: []object{}})
		case "PUT /inner/api/rbac/agents/user-access-policies":
			var body map[string][]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || !slices.Equal(body["account_ids"], []string{creator}) || !slices.Equal(body["access_policy_ids"], []string{"default"}) {
				t.Error(body)
			}
			writes = append(writes, "members-"+agent)
			send(object{})
		case "PUT /inner/api/rbac/access-policies/creator-member-bindings":
			if agent != fresh || q.Get("resource_type") != "agent" {
				t.Error(r.URL)
			}
			writes = append(writes, "creator")
			if fail {
				w.WriteHeader(400)
				return
			}
			send(object{"data": []object{}})
		case "PUT /inner/api/rbac/agents/whitelist":
			var body map[string]bool
			if json.NewDecoder(r.Body).Decode(&body) != nil || !body["automatic_include_workspace_members"] {
				t.Error(body)
			}
			writes = append(writes, "final-"+agent)
			configured[agent] = true
			send(object{"scope": "all", "automatic_include_workspace_members": true})
		default:
			t.Error("unexpected", r.URL)
		}
	}))
	defer api.Close()
	d.env = append(d.env, "ENTERPRISE_RBAC_API_URL="+api.URL, "ENTERPRISE_API_SECRET_KEY=test", "RBAC_ENABLED=true")
	args := []string{"rbac-migrate-agent-permissions", "--batch-size=1", "--agent-batch-size=2", "--member-batch-size=2"}
	out := d.operatorCommand(true, "", args...)
	for _, want := range []string{`"tenants":2`, `"roles":4`, `"templates":1`, `"skipped_roles":2`, `"agents":2`, `"initialized":1`, `"reason":"missing_whitelist_scope"`, `"reason":"no_creator"`, `"backing_app_account_ids":["a","b"]`, `"bound_policies":["agent.full_access"]`} {
		if !strings.Contains(out, want) {
			t.Fatal(want, out)
		}
	}
	if strings.Count(out, "agent_manage_role_template_migration_proposed_change") != 1 {
		t.Fatal(out)
	}
	args = append(args, "--apply", "--tenant-id", tenant)
	out = d.operatorCommand(false, "", args...)
	if !strings.Contains(out, "agent_access_bootstrap_failed") || !strings.Contains(out, fresh) {
		t.Fatal(out)
	}
	mu.Lock()
	if configured[fresh] {
		t.Error("published before creator binding")
	}
	fail = false
	mu.Unlock()
	d.operatorCommand(true, "", args...)
	out = d.operatorCommand(true, "", args...)
	if !strings.Contains(out, `"initialized":3`) || !strings.Contains(out, `"agents":0`) {
		t.Fatal(out)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, id := range []string{fresh, legacy} {
		want := []string{"members-" + legacy, "final-" + legacy}
		if id == fresh {
			want = []string{"members-" + fresh, "creator", "members-" + fresh, "creator", "final-" + fresh}
		}
		got := []string{}
		for _, write := range writes {
			if strings.HasSuffix(write, id) || write == "creator" && id == fresh {
				got = append(got, write)
			}
		}
		if !slices.Equal(want, got) {
			t.Fatal(writes)
		}
	}
}
