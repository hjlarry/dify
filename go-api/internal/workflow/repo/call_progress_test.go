package repo_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func TestAgentCallProgress(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	ctx := t.Context()
	c := activeChild(t, s, p, tgt)
	d := domain.CallPermit{Parent: p, ID: c.ID, Token: c.Token}
	deltas := []domain.CallDelta{{ID: "1-0", Text: "查找"}, {ID: "1-1", Text: " ticket=secret"}, {ID: "2-0", Text: "suffix"}, {ID: "3-0", Text: " 完成"}, {ID: "4-0", Text: " 完成"}}
	post := func(ds []domain.CallDelta) {
		t.Helper()
		if err := s.AppendCallProgress(ctx, d, ds); err != nil {
			t.Fatal(err)
		}
	}
	post(deltas[:2])
	post(deltas[:2])
	if _, err := s.SupplementCall(ctx, p, c.ID, domain.CallPost{Key: "more", Kind: "supplement", Payload: "keep going"}); err != nil {
		t.Fatal(err)
	}
	post(deltas)
	post(deltas)
	post(deltas[:1])
	if err := s.AppendCallProgress(ctx, d, []domain.CallDelta{{ID: "4-0", Text: "replaced"}}); !errors.Is(err, domain.ErrMessageChanged) {
		t.Fatal(err)
	}
	_, page, err := s.QueryCall(ctx, p, c.ID, 0)
	if err != nil || len(page.Items) != 3 || !strings.Contains(string(page.Items[0].Payload), "secret") || !strings.Contains(string(page.Items[2].Payload), "suffix 完成 完成") {
		t.Fatal(page, err)
	}
	var logged string
	if err = s.Pool.QueryRow(ctx, `SELECT string_agg(log_payload->>'text','' ORDER BY sequence) FROM agent_call_messages WHERE call_id=$1 AND kind='progress'`, c.ID).Scan(&logged); err != nil || logged != "查找 ticket=[redacted] 完成 完成" {
		t.Fatal(logged, err)
	}
	other := activeChild(t, s, p, tgt)
	d.ID, d.Token = other.ID, other.Token
	post(deltas[2:3])
	if err = s.Pool.QueryRow(ctx, `SELECT log_payload->>'text' FROM agent_call_messages WHERE call_id=$1`, d.ID).Scan(&logged); err != nil || logged != "suffix" {
		t.Fatal(logged, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_call_messages SET log_payload='{"text":"ticket=[redacted]"}' WHERE call_id=$1`, d.ID)
	post([]domain.CallDelta{{ID: "5-0", Text: "suffix again"}})
	if err = s.Pool.QueryRow(ctx, `SELECT log_payload->>'text' FROM agent_call_messages WHERE call_id=$1 AND sequence=2`, d.ID).Scan(&logged); err != nil || logged != " again" {
		t.Fatal(logged, err)
	}
}
