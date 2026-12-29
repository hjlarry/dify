package repo_test

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func receiptState(native string, receipts ...domain.ResultReceipt) map[string]any {
	return map[string]any{"layers": map[string]any{"agent_call": map[string]any{"run_id": native, "receipts": receipts}}}
}

func TestAgentCallWaitReceipts(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	c := activeChild(t, s, p, tgt)
	ctx := t.Context()
	if v, err := s.WaitCall(ctx, p, c.ID, 0, nil); err != nil || v.Kind != "pending" || v.Sequence != 0 {
		t.Fatal(v, err)
	}
	m, err := s.ChildMailbox(ctx, domain.ChildRequest{ChildIdentity: c, Action: "request_input", Post: domain.CallPost{Key: "question", Kind: "needs_input", Payload: map[string]any{"question": "details?"}}})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s.WaitCall(ctx, p, c.ID, 0, nil); err != nil || v.Kind != "actionable" || v.Sequence != m.Sequence {
		t.Fatal(v, err)
	}
	seen := []domain.CallQuestion{{ID: c.ID, Sequence: m.Sequence}}
	if v, err := s.WaitCall(ctx, p, c.ID, 1, seen); err != nil || v.Kind != "already_in_context" {
		t.Fatal(v, err)
	}
	if _, err = s.SupplementCall(ctx, p, c.ID, domain.CallPost{Kind: "supplement", Key: "reply", Payload: "yes"}); err != nil {
		t.Fatal(err)
	}
	if v, err := s.WaitCall(ctx, p, c.ID, 0, seen); err != nil || v.Kind != "pending" || v.Sequence != 2 {
		t.Fatal(v, err)
	}
	d := domain.CallPermit{Parent: p, ID: c.ID, Token: c.Token}
	if err = s.FinishCall(ctx, d, domain.CallTerminal{Key: "native:5", Status: "succeeded", Output: 25}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	offers := make(chan string, 8)
	for range 8 {
		wg.Go(func() {
			v, err := s.WaitCall(ctx, p, c.ID, 1, seen)
			if err != nil || v.Kind != "terminal" || v.Key != "native:5" || v.Status != "succeeded" || string(v.Payload) != "25" || !domain.CallUUID(v.Token) {
				t.Error(v, err)
			}
			offers <- v.Token
		})
	}
	wg.Wait()
	close(offers)
	r := domain.ResultReceipt{ID: c.ID, Token: <-offers}
	for token := range offers {
		if token != r.Token {
			t.Fatal("replaced delivery token")
		}
	}
	native := strings.ReplaceAll(p.Native, "-", "")
	for _, bad := range []map[string]any{
		receiptState(uuid.NewString(), r),
		receiptState(native, domain.ResultReceipt{ID: c.ID, Token: uuid.NewString()}),
		receiptState(native, r, domain.ResultReceipt{ID: uuid.NewString(), Token: r.Token}),
	} {
		if err = s.AckCallSnapshot(ctx, p, native, bad); !errors.Is(err, domain.ErrCallReceipt) {
			t.Fatal(err)
		}
	}
	if v, _, err := s.QueryCall(ctx, p, c.ID, 0); err != nil || v.Consumed {
		t.Fatal(v, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_call_parent_runs SET output_sealed_at=now() WHERE id=$1`, p.ID)
	state := receiptState(native, r)
	if err = s.AckCallSnapshot(ctx, p, native, state); err != nil {
		t.Fatal(err)
	}
	if v, _, err := s.QueryCall(ctx, p, c.ID, 0); err != nil || !v.Consumed {
		t.Fatal(v, err)
	}
	if err = s.AckCallSnapshot(ctx, p, p.Native, receiptState(p.Native, r)); !errors.Is(err, domain.ErrCallCheckpoint) {
		t.Fatal(err)
	}
	if err = s.CloseCallParent(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err = s.AckCallSnapshot(ctx, p, native, state); err != nil {
		t.Fatal(err)
	}
	if v, err := s.WaitCall(ctx, p, c.ID, 0, nil); err != nil || v.Kind != "closed" {
		t.Fatal(v, err)
	}
}

func TestAgentCallPartialEvents(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	c := activeChild(t, s, p, tgt)
	ctx := t.Context()
	add := func(from, to int) {
		pgtest.Exec(t, s.Pool, `INSERT INTO agent_call_messages(id,tenant_id,call_id,sequence,message_key,message_key_digest,fingerprint,kind,payload,created_at)
 SELECT gen_random_uuid(),$1,$2,n,n::text,n::text,'x','progress',to_jsonb(n),now() FROM generate_series($3::int,$4::int) n`, p.Tenant, c.ID, from, to)
	}
	add(1, 21)
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET deadline_at=now()-interval '10 seconds' WHERE id=$1`, c.ID)
	if v, err := s.WaitCall(ctx, p, c.ID, 10, nil); err != nil || v.Kind != "ended" || v.Reason != "deadline_exceeded" || len(v.Partial) != 21 {
		t.Fatal(v, err)
	}
	d := domain.CallPermit{Parent: p, ID: c.ID, Token: c.Token}
	if err := s.FinishCall(ctx, d, domain.CallTerminal{Key: "native:22", Status: "failed", Reason: "native_failed"}); err != nil {
		t.Fatal(err)
	}
	add(22, 24)
	v, err := s.WaitCall(ctx, p, c.ID, 0, nil)
	if err != nil || v.Kind != "terminal" || v.Reason != "native_failed" || len(v.Partial) != 20 || v.Partial[0].Sequence != 2 || v.Partial[19].Sequence != 21 {
		t.Fatal(v, err)
	}
	if err = s.AckCallSnapshot(ctx, p, p.Native, receiptState(p.Native, domain.ResultReceipt{ID: c.ID, Token: v.Token})); err != nil {
		t.Fatal(err)
	}
	if v, err = s.WaitCall(ctx, p, c.ID, 0, nil); err != nil || v.Kind != "already_in_context" || v.Token != "" {
		t.Fatal(v, err)
	}
}
