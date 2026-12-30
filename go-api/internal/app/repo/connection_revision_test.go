package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLoadPersonalConnectionRevision(t *testing.T) {
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	ctx := t.Context()
	tenant, app := uuid.NewString(), uuid.NewString()
	c := connection.ContractFor(tenant, app, nil)
	snapshot, err := c.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.ConnectionRevision(ctx, tenant, app, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.LoadConnectionRevision(ctx, tenant, app, rev); err != nil || !got.Compatible(c, nil) {
		t.Fatal(got, err)
	}
	reject := func(scope, id, key string) {
		t.Helper()
		if _, e := s.LoadConnectionRevision(ctx, scope, id, key); !errors.Is(e, connection.ErrRevisionChanged) {
			t.Fatal("expected new consent", e)
		}
	}
	reject(uuid.NewString(), app, rev)
	reject(tenant, uuid.NewString(), rev)
	reject(tenant, app, "bad")
	pgtest.Exec(t, db, `UPDATE end_user_connection_revisions SET snapshot='{}' WHERE id=$1`, rev)
	reject(tenant, app, rev)
}
