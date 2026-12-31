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

func TestRBACDatasetPermissionCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, actor, dataset, other, otherDataset := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	a, b, revoked, foreign := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if a > b {
		a, b = b, a
	}
	pgtest.Exec(t, db, `INSERT INTO datasets(id,tenant_id,name,created_by,maintainer,permission) VALUES
 ($1,$2,'partial',$3,gen_random_uuid(),'partial_members'),(gen_random_uuid(),$2,'private',$3,$3,'only_me'),
 (gen_random_uuid(),$2,'everyone',$3,$3,'all_team_members'),($4,$5,'other',$3,$3,'unsupported')`, dataset, tenant, actor, otherDataset, other)
	pgtest.Exec(t, db, `INSERT INTO dataset_permissions(dataset_id,tenant_id,account_id,has_permission) VALUES
 ($1,$2,$3,true),($1,$2,$4,true),($1,$2,$3,true),($1,$2,$5,false),($1,$6,$7,true)`, dataset, tenant, b, a, revoked, other, foreign)
	const cmd = "rbac-migrate-dataset-permissions"
	out := d.run("worker", "data-migrate", cmd, "--batch-size=1", "--tenant-id", tenant)
	if strings.Contains(out, revoked) || strings.Contains(out, foreign) || strings.Contains(out, otherDataset) ||
		strings.Count(out, `"event":"dataset_permission_migration_proposed_change"`) != 5 ||
		strings.Count(out, `"action":"replace_user_access_policies"`) != 2 ||
		strings.Count(out, `"legacy_partial_member_ids":[]`) != 2 ||
		!strings.Contains(out, `"legacy_partial_member_ids":["`+a+`","`+b+`"]`) ||
		!strings.Contains(out, `"rbac_whitelist_scope":"all"`) || !strings.Contains(out, `"migrated":0`) {
		t.Fatal(out)
	}
	d.operatorCommand(false, "", cmd, "--apply", "--dataset-id", dataset)
	d.operatorCommand(false, "", cmd, "--apply", "--dry-run")
	d.operatorCommand(false, "", cmd, "--batch-size=0")
	var mu sync.Mutex
	var calls []string
	reject := true
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		if q.Get("dataset_id") != dataset || r.Method != "PUT" || r.Header.Get("X-Inner-Tenant-Id") != tenant || r.Header.Get("X-Inner-Account-Id") != actor || r.Header.Get("Enterprise-Api-Secret-Key") != "test" {
			t.Errorf("bad migration target %s", r.URL)
		}
		var raw json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Error(err)
		}
		member := q.Get("account_id")
		calls = append(calls, member)
		switch r.URL.Path {
		case "/inner/api/rbac/datasets/whitelist":
			if member != "" || string(raw) != `{"automatic_include_workspace_members":false}` {
				t.Error(string(raw))
			}
		case "/inner/api/rbac/datasets/user-access-policies":
			if string(raw) != `{"access_policy_ids":["default"]}` {
				t.Error(string(raw))
			}
			if reject {
				w.WriteHeader(400)
				return
			}
		default:
			t.Error(r.URL)
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer api.Close()
	d.env = append(d.env, "ENTERPRISE_RBAC_API_URL="+api.URL, "ENTERPRISE_API_SECRET_KEY=test", "RBAC_ENABLED=true")
	d.run("worker", cmd, "--dry-run", "--dataset-id", dataset)
	d.run("worker", cmd, "--apply", "--tenant-id", other, "--dataset-id", dataset)
	d.operatorCommand(false, "", cmd, "--apply", "--dataset-id", otherDataset)
	args := []string{cmd, "--apply", "--dataset-id", dataset}
	out = d.operatorCommand(false, "", args...)
	if !strings.Contains(out, dataset) || !strings.Contains(out, a) {
		t.Fatal(out)
	}
	mu.Lock()
	reject = false
	mu.Unlock()
	out = d.operatorCommand(true, "", args...)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, []string{"", a, "", a, b}) || !strings.Contains(out, `"policies":2`) {
		t.Fatal(calls, out)
	}
}
