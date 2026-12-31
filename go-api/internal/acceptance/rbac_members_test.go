package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestMemberRoleMigration(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenants := []string{uuid.NewString(), uuid.NewString()}
	var mu sync.Mutex
	owners := map[string]string{}
	expected := map[string]map[string]string{}
	bound := map[string][]string{}
	tags := []string{"normal", "editor", "admin", "dataset_operator", "owner"}
	for _, tenant := range tenants {
		expected[tenant] = map[string]string{}
		for i, tag := range tags {
			actor := uuid.NewString()
			role := tenant + "-" + tag
			expected[tenant][actor] = role
			if i == 0 {
				bound[actor] = []string{role, "custom"}
			}
			if tag == "owner" {
				owners[tenant] = actor
				bound[actor] = []string{role}
			}
			if tag == "admin" {
				bound[actor] = []string{tenant + "-editor"}
			}
			pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(id,tenant_id,account_id,role) VALUES
 (overlay(gen_random_uuid()::text placing $1::text from 1 for 1)::uuid,$2,$3,$4)`, string(rune('1'+i)), tenant, actor, tag)
		}
	}
	var lists, checks, writes int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		tenant := r.Header.Get("X-Inner-Tenant-Id")
		if owners[tenant] == "" || owners[tenant] != r.Header.Get("X-Inner-Account-Id") {
			t.Error("wrong operator")
			w.WriteHeader(403)
			return
		}
		roles := func(member string) []object {
			var out []object
			for _, id := range bound[member] {
				out = append(out, object{"id": id, "name": "role", "tenant_id": tenant})
			}
			return out
		}

		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/rbac/roles":
			lists++
			var data []object
			for _, tag := range tags {
				data = append(data, object{"id": tenant + "-" + tag, "role_tag": tag, "is_builtin": true, "tenant_id": tenant, "category": "global_system_default", "name": tag})
			}
			_ = json.NewEncoder(w).Encode(object{"data": data})
		case "POST /inner/api/rbac/members/rbac-roles/batch":
			checks++
			var body map[string][]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body["member_ids"]) == 0 || len(body["member_ids"]) > 3 {
				t.Error("batch limit")
				return
			}
			results := object{}
			for _, member := range body["member_ids"] {
				if expected[tenant][member] == "" {
					t.Error("foreign account")
					return
				}
				results[member] = roles(member)
			}
			_ = json.NewEncoder(w).Encode(results)
		case "PUT /inner/api/rbac/members/rbac-roles":
			member := r.URL.Query().Get("account_id")
			var body map[string][]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body["role_ids"]) != 1 || body["role_ids"][0] != expected[tenant][member] || member == owners[tenant] {
				t.Error("unexpected role replacement")
				return
			}
			bound[member] = body["role_ids"]
			writes++
			_ = json.NewEncoder(w).Encode(object{"account_id": member, "roles": roles(member)})
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	d.env = append(d.env, "RBAC_ENABLED=true", "ENTERPRISE_RBAC_API_URL="+api.URL, "ENTERPRISE_API_SECRET_KEY=mock")
	args := []string{"rbac-migrate-member-roles", "--db-batch-size", "2", "--api-batch-size", "3", "--workers", "3"}
	d.operatorCommand(false, "", append(args, "--workers", "0")...)
	d.operatorCommand(false, "", append(args, "--tenant-id", tenants[0])...)
	d.env = append(d.env, "DATASET_OPERATOR_ENABLED=true")
	out := d.run("worker", append(args, "--dry-run", "--tenant-id", tenants[0])...)
	if !strings.Contains(out, `"scanned":5`) || strings.Contains(out, tenants[1]) {
		t.Fatal(out)
	}
	mu.Lock()
	if lists != 2 || checks != 0 || writes != 0 {
		t.Error("dry-run or invalid role made changes")
	}
	mu.Unlock()
	out = d.run("worker", args...)
	if !strings.Contains(out, `"tenants":2,"scanned":10,"migrated":8,"skipped":2`) {
		t.Fatal(out)
	}
	out = d.run("worker", args...)
	if !strings.Contains(out, `"migrated":0,"skipped":10`) {
		t.Fatal(out)
	}
	mu.Lock()
	defer mu.Unlock()
	if lists != 6 || checks != 8 || writes != 8 {
		t.Fatal(lists, checks, writes)
	}
	for _, group := range expected {
		for member, role := range group {
			if len(bound[member]) != 1 || bound[member][0] != role {
				t.Fatal("bad binding")
			}
		}
	}
}
