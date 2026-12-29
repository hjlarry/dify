package repo

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func TestMembershipEpoch(t *testing.T) {
	pg := pgtest.Open(t)
	ctx := t.Context()
	tenant, foreign, owner := uuid.NewString(), uuid.NewString(), uuid.NewString()
	key := "dify-kfs-greenfield-activation:" + tenant
	anchor := uuid.NewSHA1(uuid.NameSpaceURL, []byte(key)).String()
	space, broken := uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, pg, query, args...) }
	exec("INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','owner@example.org','active')", owner)
	exec("INSERT INTO tenants(id,name) VALUES($1,'Main'),($2,'Other')", tenant, foreign)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$3,'owner'),($2,$3,'owner')", tenant, foreign, owner)
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,state,provisioning_key,lifecycle_operation_id)
      VALUES($1,$2,$3,'deleted',$4,$1),($5,$2,$3,'provisioning','space',NULL),(gen_random_uuid(),$6,$3,'provisioning','other',NULL)`, anchor, tenant, owner, key, space, foreign)
	exec("INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id,membership_epoch) VALUES($1,$2,6)", tenant, space)
	change := func() error {
		return pgx.BeginFunc(ctx, pg, func(tx pgx.Tx) error {
			_, err := advanceMembership(ctx, sqlc.New(tx), tenant)
			return err
		})
	}
	if err := change(); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE knowledge_fs_control_spaces SET lifecycle_operation_id=NULL WHERE id=$1", anchor)
	if err := change(); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal("incomplete anchor identity accepted", err)
	}
	exec("UPDATE knowledge_fs_control_spaces SET lifecycle_operation_id=id WHERE id=$1", anchor)
	exec("INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,state,provisioning_key) VALUES($1,$2,$3,'provisioning','broken')", broken, tenant, owner)
	if err := change(); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal("missing version accepted", err)
	}
	exec("INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id,membership_epoch) VALUES($1,$2,9007199254740991)", tenant, broken)
	if err := change(); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal("epoch exhaustion", err)
	}
	var epoch int64
	if err := pg.QueryRow(ctx, "SELECT membership_epoch FROM knowledge_fs_authorization_revisions WHERE tenant_id=$1 AND control_space_id=$2", tenant, space).Scan(&epoch); err != nil || epoch != 7 {
		t.Fatal("partial membership write", epoch, err)
	}
}
