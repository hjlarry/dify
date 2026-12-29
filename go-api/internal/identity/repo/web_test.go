package repo

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestPublishedSiteVisitor(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	store := New(pool, "")
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, pool, q, args...) }
	app, tenant, other, owner := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	version := uuid.NewString()
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,workflow_id) VALUES($1,$2,'Shared','workflow',true,false,$3),($4,$5,'Shared','workflow',true,false,$3)`, app, tenant, version, other, uuid.NewString())
	exec(`INSERT INTO sites(app_id,title,code,default_language,customize_token_strategy,custom_disclaimer) VALUES ($1,'First','site','en-US','not_allow',''),($2,'Other','site','en-US','not_allow','')`, app, other)
	exec(`INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES($1,$2,$3,$4,'workflow','draft','{}','{}',now())`, version, tenant, app, owner)
	missing := func(id string) {
		t.Helper()
		if _, err := store.WebPublication(ctx, "site", id, ""); !errors.Is(err, domain.ErrWebMissing) {
			t.Fatal("published", id, err)
		}
	}
	missing("")
	exec("UPDATE workflows SET version='live' WHERE id=$1", version)
	missing(other)
	load := func() domain.WebApp {
		t.Helper()
		site, err := store.WebPublication(ctx, "site", app, "")
		if err != nil || site.Tenant != tenant || site.Code != "site" {
			t.Fatal(site, err)
		}
		return site.WebApp
	}
	s := load()
	linked := uuid.NewString()
	exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id,account_id,is_anonymous) VALUES($1,$2,$3,'browser','known',$4,false)`, linked, tenant, app, owner)
	var ids [10]string
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			user, err := store.IssueVisitor(ctx, s, "known")
			if err != nil || user.Linked || user.User == linked || user.User == "" || user.Session != "known" {
				t.Error(user, err)
			}
			ids[i] = user.User
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatal(ids)
		}
	}
	if got, err := store.WebPublication(ctx, "site", app, ids[0]); err != nil || got.Linked || got.Session != "known" {
		t.Fatal(got, err)
	}
	if got, err := store.WebPublication(ctx, "site", app, linked); err != nil || !got.Linked {
		t.Fatal(got, err)
	}
	first, err := store.IssueVisitor(ctx, s, "")
	if err != nil || uuid.Validate(first.Session) != nil {
		t.Fatal(first, err)
	}
	next, err := store.IssueVisitor(ctx, s, "")
	if err != nil || next.User == first.User || next.Session == first.Session {
		t.Fatal(next, err)
	}
	exec("UPDATE sites SET code='changed' WHERE id=$1", s.Site)
	if _, err = store.IssueVisitor(ctx, s, "late"); !errors.Is(err, domain.ErrWebMissing) {
		t.Fatal(err)
	}
	exec("UPDATE sites SET code='site' WHERE id=$1", s.Site)
	exec("UPDATE workflows SET version='draft' WHERE id=$1", version)
	if _, err = store.IssueVisitor(ctx, s, "late"); !errors.Is(err, domain.ErrWebMissing) {
		t.Fatal(err)
	}
	var n int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM end_users WHERE app_id=$1 AND account_id IS NULL AND is_anonymous AND external_user_id IS NULL", app).Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	exec("UPDATE apps SET mode='chat',app_model_config_id=$2 WHERE id=$1", app, version)
	exec("INSERT INTO app_model_configs(id,app_id) VALUES($1,$2)", version, other)
	missing(app)
	exec("UPDATE app_model_configs SET app_id=$1 WHERE id=$2", app, version)
	if load().ModelConfig != version {
		t.Fatal("model config")
	}
	exec("UPDATE apps SET mode='agent' WHERE id=$1", app)
	g := uuid.NewString()
	exec(`INSERT INTO agents(id,tenant_id,app_id,name,description,role,scope,source,active_config_snapshot_id) VALUES ($1,$2,$3,'Agent','','','roster','agent_app',$4)`, g, tenant, app, version)
	exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES($1,$2,$3,1,'{}')`, version, tenant, g)
	missing(app)
	exec(`INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation) VALUES(gen_random_uuid(),$1,$2,$3,1,'publish_draft')`, tenant, g, version)
	if load().Mode != "agent" {
		t.Fatal("revision not visible")
	}
	exec("UPDATE apps SET enable_site=false WHERE id=$1", app)
	missing(app)
}
