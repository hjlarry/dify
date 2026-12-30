package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSpaceAdminTags(t *testing.T) {
	ctx := t.Context()
	s, a, id := spaceAdmin(t)
	first, last, foreign, app := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO tags(id,tenant_id,type,name,created_by,created_at) VALUES
 ($1,$5,'knowledge','Old',$6,now()-interval '2 day'),($2,$5,'knowledge','New',$6,now()),($3,gen_random_uuid(),'knowledge','Private',$6,now()),($4,$5,'app','App',$6,now())`, first, last, foreign, app, a.Tenant, a.Account)
	if tags, err := s.SpaceTags(ctx, a, []string{first, last, first}); err != nil || len(tags) != 2 || tags[0].ID != first || tags[1].Name != "New" {
		t.Fatal(tags, err)
	}
	for _, bad := range []string{app, foreign, uuid.NewString(), ""} {
		if _, err := s.SpaceTags(ctx, a, []string{last, bad}); !errors.Is(err, domain.ErrProductTags) {
			t.Fatal(bad, err)
		}
	}
	viewer := a
	viewer.Account = id
	if _, err := s.SpaceTags(ctx, viewer, nil); !errors.Is(err, domain.ErrProductSpace) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_control_spaces SET visibility='all_team_members' WHERE id=$1`, a.Control)
	tags, err := s.SpaceTags(ctx, viewer, nil)
	if err != nil || len(tags) != 2 || tags[0].ID != last || tags[1].ID != first {
		t.Fatal(tags, err)
	}
	if _, err = s.SpaceTags(ctx, viewer, []string{}); !errors.Is(err, domain.ErrProductAccess) {
		t.Fatal(err)
	}
	if _, err = s.SpaceMembers(ctx, a, []domain.SpaceMember{{Account: id, Role: "editor"}}); err != nil {
		t.Fatal(err)
	}
	viewer.Permissions = []commercial.SpacePermission{commercial.SpaceRead}
	if _, err = s.SpaceTags(ctx, viewer, []string{}); !errors.Is(err, domain.ErrProductAccess) {
		t.Fatal(err)
	}
	viewer.Permissions = a.Permissions
	if tags, err = s.SpaceTags(ctx, viewer, []string{}); err != nil || tags == nil || len(tags) > 0 {
		t.Fatal(tags, err)
	}
	if tags, err = s.SpaceTags(ctx, a, nil); err != nil || tags == nil || len(tags) > 0 {
		t.Fatal(tags, err)
	}
}
