package repo_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSpaceDeletionScope(t *testing.T) {
	s, a, member := spaceAdmin(t)
	ctx := t.Context()
	scope := domain.Scope{Tenant: a.Tenant, Account: a.Account, Role: "owner"}
	other, dataset := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO knowledge_fs_control_spaces(tenant_id,owner_account_id,id,provisioning_key) VALUES($1,$2,$3,'other')`, a.Tenant, a.Account, other)
	pgtest.Exec(t, s.Pool, `INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$2,'old',$3)`, dataset, a.Tenant, a.Account)
	key := func(datasets, spaces []string) domain.Key {
		t.Helper()
		k, err := s.CreateKey(ctx, scope, domain.KeyBindings{Datasets: datasets, Spaces: spaces})
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	only := key(nil, []string{a.Control})
	both := key(nil, []string{a.Control, other})
	legacy := key([]string{dataset}, []string{a.Control})
	global := key(nil, nil)
	viewer := a
	viewer.Account = member
	if err := s.DeleteSpace(ctx, viewer); !errors.Is(err, domain.ErrProductSpace) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE knowledge_fs_control_spaces SET visibility='all_team_members' WHERE id=$1`, a.Control)
	if err := s.DeleteSpace(ctx, viewer); !errors.Is(err, domain.ErrProductAccess) {
		t.Fatal(err)
	}
	check := func(state string, commands int, exists bool) {
		t.Helper()
		var got string
		var n int
		var has bool
		err := s.Pool.QueryRow(ctx, `SELECT state,(SELECT count(*) FROM knowledge_fs_lifecycle_outbox WHERE control_space_id=$1),
 EXISTS(SELECT 1 FROM api_tokens WHERE id=$2) FROM knowledge_fs_control_spaces WHERE id=$1`, a.Control, only.ID).Scan(&got, &n, &has)
		if err != nil || state != got || n != commands || has != exists {
			t.Fatal(got, n, has, err)
		}
	}
	pgtest.Exec(t, s.Pool, `CREATE TABLE hold_key (id uuid REFERENCES api_tokens(id))`)
	pgtest.Exec(t, s.Pool, `INSERT INTO hold_key VALUES($1)`, only.ID)
	if err := s.DeleteSpace(ctx, a); err == nil {
		t.Fatal("missing cleanup failure")
	}
	check("active", 0, true)
	pgtest.Exec(t, s.Pool, `DELETE FROM hold_key`)
	done := make(chan error, 16)
	for range cap(done) {
		go func() { done <- s.DeleteSpace(ctx, a) }()
	}
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	check("deleting", 1, false)
	keys, err := s.Keys(ctx, scope)
	if err != nil || len(keys) != 3 {
		t.Fatal(err, len(keys))
	}
	for _, k := range keys {
		switch k.ID {
		case global.ID:
			if len(k.Datasets)+len(k.Spaces) != 0 {
				t.Error("global key changed")
			}
		case legacy.ID:
			if !slices.Equal(k.Datasets, []string{dataset}) || len(k.Spaces) != 0 {
				t.Error("lost dataset restriction")
			}
		case both.ID:
			if !slices.Equal(k.Spaces, []string{other}) || len(k.Datasets) != 0 {
				t.Error("lost surviving space restriction")
			}
		default:
			t.Error("unexpected key")
		}
	}
	if _, err := s.CreateKey(ctx, scope, domain.KeyBindings{Spaces: []string{a.Control}}); err == nil {
		t.Fatal("bound key to a deleting space")
	}
}
