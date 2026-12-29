package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func TestAgentCallFileDelivery(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, target := callableParent(t, s)
	child := activeChild(t, s, p, target)
	add := func(run string) string {
		id := uuid.NewString()
		pgtest.Exec(t, s.Pool, `INSERT INTO tool_files(id,user_id,tenant_id,file_key,mimetype,name,size,agent_run_id)
            VALUES($1,$2,$3,'key','text/plain','result.txt',12,$4)`, id, p.User, p.Tenant, run)
		return id
	}
	first, second, other := add(child.Run), add(child.Run), add(uuid.NewString())
	slot := domain.FileSlot{Name: "docs", Kind: "array[file]", Index: 1}
	publish := func(id string, want error) {
		t.Helper()
		got, err := s.PublishCallFile(ctx, p, child, id, "key", &slot)
		if !errors.Is(err, want) || err == nil && got.Reference != engine.FileReference(id) {
			t.Fatal(got, err)
		}
	}
	publish(other, domain.ErrCallFileDenied)
	publish(first, nil)
	publish(first, nil)
	publish(second, domain.CallError("file_position_conflict"))
	slot.Kind, slot.Index = "file", 0
	publish(second, domain.CallError("file_variable_type_conflict"))
	v, _, err := s.QueryCall(ctx, p, child.ID, 0)
	if err != nil || len(v.Files) != 1 || v.Files[0].Reference != engine.FileReference(first) {
		t.Fatal(err, v.Files)
	}
	slot.Kind = "array[file]"
	publish(second, nil)
	if err = s.FinishCall(ctx, domain.CallPermit{Parent: p, ID: child.ID, Token: child.Token}, domain.CallTerminal{Status: "succeeded", Key: "native:7", Output: "ok"}); err != nil {
		t.Fatal(err)
	}
	publish(second, domain.ErrCallFileDenied)
	u, err := s.WaitCall(ctx, p, child.ID, 0, nil)
	if err != nil || len(u.Files) != 2 || u.Files[1].Reference != engine.FileReference(second) {
		t.Fatal(err, u.Files)
	}
}
