package repo_test

import (
	"math"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenAppsVisibilityBeforePagination(t *testing.T) {
	s, sc := fixture(t)
	db := s.Pool
	older := uuid.NewString()
	pgtest.Exec(t, db, "UPDATE accounts SET status='active' WHERE id=$1", sc.Account)
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name,created_at) VALUES ($1,'Older','2021-01-01')", older)
	pgtest.Exec(t, db, "INSERT INTO tenant_account_joins(account_id,tenant_id,role,current) VALUES($1,$2,'editor',false)", sc.Account, older)
	one, two, own := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,updated_at,maintainer) VALUES
 ($1,$4,'Late','workflow',false,true,'2025-01-05',NULL),
 ($2,$5,'B','chat',false,true,'2023-01-04',NULL),
 ($3,$5,'Own 10%','agent-chat',true,true,'2021-01-02',$6),
 (gen_random_uuid(),$5,'Hidden','chat',true,true,'2026-01-06',NULL),
 (gen_random_uuid(),$4,'API off','workflow',true,false,'2025-01-06',NULL),
 (gen_random_uuid(),$4,'Excluded','completion',false,true,'2025-01-07',NULL)`, one, two, own, sc.Tenant, older, sc.Account)
	f := domain.OpenAppsFilter{Account: sc.Account, AllApps: true, Page: 1, Limit: 2, Workspaces: []domain.OpenWorkspace{{Tenant: sc.Tenant, All: true}, {Tenant: older, Allowed: []string{two}}}}
	check := func(total int, ids ...string) {
		t.Helper()
		rows, n, err := s.OpenApps(t.Context(), f)
		if err != nil || n != total || len(rows) != len(ids) {
			t.Fatal(rows, n, err)
		}
		for i, id := range ids {
			if rows[i].ID != id || rows[i].WorkspaceName == "" {
				t.Fatal(rows)
			}
		}
	}
	check(3, two, own)
	f.Page = 2
	check(3, one)
	f.Page = math.MaxInt
	check(3)
	f.Page = 1
	f.Mode = "chat"
	check(1, two)
	f.ExactID = one
	check(1, one)
	f.Mode, f.ExactID, f.Search = "", "", "%"
	check(1, own)
	f.Search, f.AllApps = " ", false
	check(0)
	f.Search = ""
	f.Bound = []string{two}
	check(1, two)
	pgtest.Exec(t, db, "DELETE FROM tenant_account_joins WHERE account_id=$1 AND tenant_id=$2", sc.Account, older)
	check(0)
	f.Account = ""
	check(1, two)
	pgtest.Exec(t, db, "UPDATE tenants SET status='archive' WHERE id=$1", older)
	check(0)
}
