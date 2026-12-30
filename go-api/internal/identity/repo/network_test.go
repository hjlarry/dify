package repo_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestNetworkApps(t *testing.T) {
	db := pgtest.Open(t)
	tenant, other, agent := uuid.NewString(), uuid.NewString(), uuid.NewString()
	active, hidden, old, external, plain := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `insert into apps(id,tenant_id,name,mode,status,enable_site,enable_api) values
 ($1,$6,'current','agent','normal',true,true),($2,$6,'private','agent','normal',true,true),
 ($3,$6,'old','workflow','archived',true,true),($4,$7,'foreign','workflow','normal',true,true),
 ($5,$6,'plain','chat','normal',false,false)`, active, hidden, old, external, plain, tenant, other)
	pgtest.Exec(t, db, `insert into agents(id,tenant_id,name,description,role,scope,source,status,app_id,backing_app_id) values
 ($1,$2,'Active','','','roster','imported','active',$3,null),
 (gen_random_uuid(),$2,'Hidden','','','workflow_only','agent_app','active',null,$4),
 (gen_random_uuid(),$2,'Archived','','','roster','agent_app','archived',$5,null)`, agent, tenant, active, hidden, plain)
	store := repo.New(db, t.TempDir())
	apps, err := store.NetworkApps(t.Context(), tenant, []string{active, active, "missing", hidden, old, external, plain})
	if err != nil || len(apps) != 2 || apps[plain].Name != "plain" || apps[plain].BoundAgent != nil || apps[active].BoundAgent == nil || *apps[active].BoundAgent != agent {
		t.Fatal(apps, err)
	}
	if rows, err := store.NetworkApps(t.Context(), other, []string{active, external}); err != nil || len(rows) != 1 || rows[external].Name != "foreign" {
		t.Fatal(rows, err)
	}
}
