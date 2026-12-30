package repo_test

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeKeyIsolation(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	s := &repo.Store{Pool: pool}
	tenant, other, owner, first, second, foreign, space := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, pool, "INSERT INTO tenants(id,name) VALUES($1,'A'),($2,'B')", tenant, other)
	pgtest.Exec(t, pool, "INSERT INTO accounts(id,name,email) VALUES($1,'Owner','test@host.test')", owner)
	pgtest.Exec(t, pool, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", tenant, owner)
	pgtest.Exec(t, pool, "INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$2,'A',$3),($4,$2,'B',$3),($5,$6,'C',$3)", first, tenant, owner, second, foreign, other)
	pgtest.Exec(t, pool, "INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state) VALUES($1,$2,$3,'space',uuid_generate_v4(),'active')", space, tenant, owner)
	a := domain.Scope{Tenant: tenant, Account: owner, Role: "owner"}
	ds := a
	ds.Dataset = first
	create := func(scope domain.Scope, ids, spaces []string) domain.Key {
		t.Helper()
		k, err := s.CreateKey(ctx, scope, domain.KeyBindings{Datasets: ids, Spaces: spaces})
		if err != nil || len(k.Token) < 24 {
			t.Fatal(err)
		}
		return k
	}
	global := create(a, nil, nil)
	single := create(ds, []string{foreign}, nil)
	mixed := create(a, []string{second, first, second}, []string{space})
	fs := create(a, nil, []string{space})
	if !strings.HasPrefix(single.Token, "ds-") || !strings.HasPrefix(global.Token, "dataset-") || !slices.Equal(mixed.Datasets, []string{second, first}) {
		t.Fatal("wrong scope")
	}
	if _, err := s.CreateKey(ctx, a, domain.KeyBindings{Datasets: []string{first, foreign}}); err == nil {
		t.Fatal("foreign dataset bound")
	}
	auth := func(token, id string, want error) domain.Scope {
		t.Helper()
		scope, err := s.Authenticate(ctx, token, id)
		if !errors.Is(err, want) || err == nil && (scope.Tenant != tenant || scope.Account != owner || scope.Dataset != id) {
			t.Fatalf("admission %s: %v, want %v", id, err, want)
		}
		return scope
	}
	auth("", "", identity.ErrNoBearer)
	auth(global.Token, "", nil)
	auth(global.Token, first, nil)
	auth(global.Token, foreign, domain.ErrMissing)
	auth(single.Token, "", domain.ErrScope)
	auth(single.Token, first, nil)
	auth(single.Token, second, domain.ErrScope)
	auth(mixed.Token, second, nil)
	auth(fs.Token, first, domain.ErrScope)
	auth(fs.Token, "", domain.ErrScope)
	if err := s.EnableAPI(ctx, ds, false); err != nil {
		t.Fatal(err)
	}
	auth(global.Token, first, domain.ErrDisabled)
	if err := s.EnableAPI(ctx, ds, true); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, pool, "INSERT INTO api_tokens(tenant_id,type,token) VALUES($1,'app','app-scope')", tenant)
	auth("app-scope", first, identity.ErrInvalidKey)
	rid := uuid.NewString()
	pgtest.Exec(t, pool, "INSERT INTO resource_access_tokens(id,tenant_id,name,track_id,token,created_by) VALUES($1,$2,'key','track','sk-scope',$3)", rid, tenant, owner)
	pgtest.Exec(t, pool, "INSERT INTO resource_access_tokens_relation(id,token_id,resource_type,dataset_id) VALUES(uuid_generate_v4(),$1,'knowledge',$2),(uuid_generate_v4(),$1,'knowledge',$3)", rid, first, foreign)
	if scope := auth("sk-scope", "", nil); !scope.Resource || !slices.Equal(scope.Grants, []string{first}) {
		t.Fatal(scope)
	}
	auth("sk-scope", first, nil)
	auth("sk-scope", foreign, domain.ErrResourceScope)
	auth("sk-scope", second, domain.ErrResourceScope)
	keys, err := s.Keys(ctx, a)
	if err != nil || len(keys) != 4 {
		t.Fatal(err, len(keys))
	}
	for _, k := range keys {
		if !strings.Contains(k.Token, "...") || k.ID == mixed.ID && (!slices.Equal(k.Datasets, mixed.Datasets) || !slices.Equal(k.Spaces, mixed.Spaces)) {
			t.Fatal("scope or masking")
		}
	}
	keys, err = s.Keys(ctx, ds)
	if err != nil || len(keys) != 1 || keys[0].ID != single.ID || keys[0].Used == nil {
		t.Fatal(err, len(keys))
	}
	if err := s.DeleteKey(ctx, ds, mixed.ID); !errors.Is(err, domain.ErrKeyMissing) {
		t.Fatal(err)
	}
	if err := s.DeleteKey(ctx, ds, single.ID); err != nil {
		t.Fatal(err)
	}
	auth(single.Token, first, identity.ErrInvalidKey)

	var wg sync.WaitGroup
	results := make(chan error, 16)
	for range cap(results) {
		wg.Go(func() { _, err := s.CreateKey(ctx, a, domain.KeyBindings{}); results <- err })
	}
	wg.Wait()
	close(results)
	added := 0
	for err := range results {
		if err == nil {
			added++
		} else if !errors.Is(err, domain.ErrKeyLimit) {
			t.Fatal(err)
		}
	}
	if added != 7 {
		t.Fatal("overbooked or lost a slot", added)
	}
	pgtest.Exec(t, pool, "UPDATE tenants SET status='archive' WHERE id=$1", tenant)
	if _, err := s.Authenticate(ctx, global.Token, first); err == nil || err.Error() != "Tenant does not exist." {
		t.Fatal(err)
	}
}

func TestWorkspaceDatasetCleanup(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	s := &repo.Store{Pool: db}
	tenant, other, account := uuid.NewString(), uuid.NewString(), uuid.NewString()
	dataset, foreign, document, app := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, db, query, args...) }
	exec("INSERT INTO tenants(id,name) VALUES($1,'A'),($2,'B')", tenant, other)
	exec("INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','owner@test.com','active')", account)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", tenant, account)
	exec("INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'App','chat',true,true)", app, tenant)
	exec("INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$2,'A',$3),($4,$5,'B',$3)", dataset, tenant, account, foreign, other)
	exec("INSERT INTO app_dataset_joins(app_id,dataset_id) VALUES($1,$2)", app, dataset)
	exec(`INSERT INTO documents(id,tenant_id,dataset_id,"position",data_source_type,batch,name,created_from,created_by)
 VALUES($1,$2,$3,1,'upload_file','batch','document','web',$4)`, document, tenant, dataset, account)
	sc := domain.Scope{Tenant: tenant, Dataset: dataset, Account: account, Role: "owner"}
	key, err := s.CreateKey(ctx, sc, domain.KeyBindings{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveDataset(ctx, sc); !errors.Is(err, domain.ErrInUse) {
		t.Fatal("ordinary removal skipped usage check", err)
	}
	if ids, err := s.WorkspaceDatasetIDs(ctx, tenant); err != nil || !slices.Equal(ids, []string{dataset}) {
		t.Fatal(ids, err)
	}
	exec("UPDATE tenants SET status='archive' WHERE id=$1", tenant)
	for _, id := range []string{foreign, dataset, dataset} {
		if err := s.RemoveWorkspaceDataset(ctx, tenant, id); err != nil {
			t.Fatal(id, err)
		}
	}
	var ok bool
	err = db.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM datasets WHERE tenant_id=$1)
  AND NOT EXISTS(SELECT 1 FROM documents WHERE id=$2)
  AND NOT EXISTS(SELECT 1 FROM api_tokens WHERE id=$3)
  AND EXISTS(SELECT 1 FROM datasets WHERE tenant_id=$4 AND id=$5)
  AND (SELECT count(*) FROM go_knowledge_jobs WHERE tenant_id=$1 AND document_id=$2 AND kind='purge')=1`, tenant, document, key.ID, other, foreign).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("tenant isolation, key revocation or purge count", err)
	}
}
