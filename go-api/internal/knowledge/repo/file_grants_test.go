package repo_test

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDeploymentFileOwnership(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	s := &repo.Store{Pool: db}
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	tenant, app, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec("INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'A','workflow',true,true)", app, tenant)
	r := domain.FileGrantRequest{App: app, Tenant: other, Subject: strings.Repeat("测", 300), Anonymous: true}
	if _, err := s.DeploymentUser(ctx, r); !errors.Is(err, domain.ErrGrantApp) {
		t.Fatal(err)
	}
	r.Tenant = tenant
	session, external := r.Session()
	exec("INSERT INTO end_users(tenant_id,app_id,type,session_id) VALUES($1,$2,'api',$3)", tenant, app, session)
	var group sync.WaitGroup
	var owners [12]domain.DeploymentUser
	for i := range owners {
		group.Go(func() {
			var err error
			owners[i], err = s.DeploymentUser(ctx, r)
			if err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	u := owners[0]
	for _, v := range owners {
		if v != u || v.User == "" {
			t.Fatal("concurrent identity mismatch")
		}
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(id=$1 AND is_anonymous AND external_user_id=$2 AND session_id=$3)
 FROM end_users WHERE type='app-deploy'`, u.User, external, session).Scan(&ok); err != nil || !ok {
		t.Fatal("wrong subject", err)
	}
	r.Subject += "x"
	second, err := s.DeploymentUser(ctx, r)
	if err != nil || second.User == u.User {
		t.Fatal(err)
	}
	for _, owner := range []domain.DeploymentUser{u, {Tenant: other, App: app, User: u.User}, {Tenant: tenant, App: other, User: u.User}} {
		if ok, err := s.DeploymentUserExists(ctx, owner); err != nil || ok != (owner == u) {
			t.Fatal(ok, err)
		}
	}
	var refs []domain.GrantFileRef
	for i := range 5 {
		id := uuid.NewString()
		role, space, actor := "end_user", tenant, u.User
		var run any
		switch i {
		case 1:
			actor = second.User
		case 2:
			space = other
		case 3:
			run = uuid.NewString()
		case 4:
			role = "account"
		}
		if i != 3 {
			exec(`INSERT INTO upload_files(id,tenant_id,created_by,created_by_role,storage_type,key,name,size,extension)
 VALUES($1,$2,$3,$4,'local','key','doc.pdf',3,'pdf')`, id, space, actor, role)
			refs = append(refs, domain.GrantFileRef{ID: id, Kind: "upload"})
		}
		if i != 4 {
			exec(`INSERT INTO tool_files(id,tenant_id,user_id,file_key,mimetype,name,size,agent_run_id)
 VALUES($1,$2,$3,'key','image/jpeg','Photo.JPG',4,$4)`, id, space, actor, run)
			refs = append(refs, domain.GrantFileRef{ID: id, Kind: "tool"})
		}
	}
	files, err := s.DeploymentFiles(ctx, u, append(refs, refs[0], domain.GrantFileRef{ID: "invalid", Kind: "tool"}))
	if err != nil || len(files) != 2 || files[refs[0]].Extension != "pdf" || files[refs[1]].Extension != "jpg" || files[refs[0]].Media != nil {
		t.Fatal(files, err)
	}
}
