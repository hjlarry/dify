package repo_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func TestAgentCallPollPages(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	p, tgt := callableParent(t, s)
	c := activeChild(t, s, p, tgt)
	pgtest.Exec(t, s.Pool, `INSERT INTO agent_call_messages(id,tenant_id,call_id,sequence,message_key,message_key_digest,fingerprint,kind,payload,created_at)
 SELECT gen_random_uuid(),$1,$2,n,n::text,n::text,'x','needs_input',jsonb_build_object('question',CASE WHEN n=1 THEN '　' ELSE n::text END),now()
 FROM generate_series(1,102) n`, p.Tenant, c.ID)
	pgtest.Exec(t, s.Pool, `INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,material_ids,status,created_at,terminal_at,terminal_key)
 SELECT gen_random_uuid(),$1,$2,$3,'dify',$4,n::text,'fp','[]','succeeded',now(),now(),n::text FROM generate_series(1,101) n`, p.Tenant, p.ID, p.Root, tgt.ID)
	poll := func(req domain.CallPoll) domain.CallInbox {
		t.Helper()
		page, err := s.PollCalls(ctx, p, req)
		if err != nil || page.State != "ready" || !page.Active {
			t.Fatal(err, page.State)
		}
		return page
	}
	first := poll(domain.CallPoll{})
	if len(first.Results) != 200 || first.Results[0].Sequence != 2 || first.Results[99].Sequence != 101 || !domain.CallUUID(first.NextQuestion) || first.Results[199].ID != first.NextCall {
		t.Fatal(len(first.Results), first.NextQuestion, first.NextCall)
	}
	if second := poll(domain.CallPoll{AfterQuestion: first.NextQuestion}); len(second.Results) != 1 || second.Results[0].Sequence != 102 || second.NextQuestion != "" {
		t.Fatal(len(second.Results))
	}
	if second := poll(domain.CallPoll{AfterCall: first.NextCall}); len(second.Results) != 1 || second.Results[0].Kind != "terminal" || second.Results[0].ID <= first.NextCall || second.NextCall != "" {
		t.Fatal(len(second.Results))
	}
	seen := domain.CallQuestion{ID: c.ID, Sequence: 2}
	if _, err := s.PollCalls(ctx, p, domain.CallPoll{Seen: []domain.CallQuestion{seen, {ID: uuid.NewString(), Sequence: 1}}}); !errors.Is(err, domain.ErrCallQuestion) {
		t.Fatal(err)
	}
	for _, req := range []domain.CallPoll{{AfterQuestion: first.NextCall}, {AfterCall: c.ID}} {
		if _, err := s.PollCalls(ctx, p, req); !errors.Is(err, domain.ErrDeliveryAnchor) {
			t.Fatal(err)
		}
	}
	if v := poll(domain.CallPoll{}); v.Results[0].Sequence != 2 || v.Results[100].Token != first.Results[100].Token {
		t.Fatal("rollback or replay lost")
	}
	next := poll(domain.CallPoll{Seen: []domain.CallQuestion{seen, seen}})
	if next.NextQuestion != "" || next.Results[0].Sequence != 3 {
		t.Fatal("seen question replayed")
	}
}

func TestAgentCallInputGap(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	ctx := t.Context()
	c := activeChild(t, s, p, tgt)
	r := domain.ChildRequest{ChildIdentity: c, Action: "request_input", Post: domain.CallPost{Key: "question", Kind: "needs_input", Payload: map[string]any{"question": "need more"}}}
	m, err := s.ChildMailbox(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	finish := func(want string, receipts ...domain.ResultReceipt) {
		t.Helper()
		v, err := s.PollCalls(ctx, p, domain.CallPoll{Finalize: true, Receipts: receipts})
		if err != nil || v.State != want || len(v.Results) != 0 {
			t.Fatal(v, err)
		}
	}
	finish("review")
	r.Question = m.Sequence
	r.Action = "expire_input"
	if v, err := s.ChildMailbox(ctx, r); err != nil || v.State != "expired" {
		t.Fatal(v, err)
	}
	finish("settling")
	inbox, err := s.PollCalls(ctx, p, domain.CallPoll{})
	if err != nil || len(inbox.Results) != 1 || !strings.Contains(string(inbox.Results[0].Payload), "input_expired") {
		t.Fatal(inbox, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET input_closed_at=now()-interval '6 seconds' WHERE id=$1`, c.ID)
	finish("review")
	d := domain.CallPermit{Parent: p, ID: c.ID, Token: c.Token}
	if err = s.FinishCall(ctx, d, domain.CallTerminal{Key: "native:2", Status: "succeeded", Output: 3}); err != nil {
		t.Fatal(err)
	}
	finish("review")
	inbox, err = s.PollCalls(ctx, p, domain.CallPoll{})
	if err != nil || inbox.Active || len(inbox.Results) != 1 || inbox.Results[0].Kind != "terminal" {
		t.Fatal(inbox, err)
	}
	receipt := domain.ResultReceipt{ID: c.ID, Token: inbox.Results[0].Token}
	finish("review", domain.ResultReceipt{ID: c.ID, Token: uuid.NewString()})
	finish("sealed", receipt)
	finish("sealed")
	if v, _, err := s.QueryCall(ctx, p, c.ID, 0); err != nil || v.Consumed {
		t.Fatal("poll acknowledged result", err)
	}
	if err = s.AckCallSnapshot(ctx, p, p.Native, receiptState(p.Native, receipt)); err != nil {
		t.Fatal(err)
	}
	if v, _, err := s.QueryCall(ctx, p, c.ID, 0); err != nil || !v.Consumed {
		t.Fatal(err)
	}
}

func TestAgentCallNestedSeal(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	p, tgt := callableParent(t, s)
	c := activeChild(t, s, p, tgt)
	child, _ := delegatedParent(t, s, p, c)
	post := domain.CallPost{Key: "match", Kind: "supplement", Payload: "before"}
	if _, err := s.SupplementCall(ctx, p, c.ID, post); err != nil {
		t.Fatal(err)
	}
	if v, err := s.PollCalls(ctx, child, domain.CallPoll{Finalize: true}); err != nil || v.State != "review" {
		t.Fatal(v, err)
	}
	pgtest.Exec(t, s.Pool, `ALTER TABLE agent_call_parent_runs ADD CONSTRAINT inject CHECK(output_sealed_at IS NULL) NOT VALID`)
	poll := domain.CallPoll{Finalize: true, After: 1}
	if _, err := s.PollCalls(ctx, child, poll); err == nil {
		t.Fatal("expected rollback")
	}
	if v, _, err := s.QueryCall(ctx, p, c.ID, 0); err != nil || !v.CanSupplement {
		t.Fatal(v, err)
	}
	pgtest.Exec(t, s.Pool, `ALTER TABLE agent_call_parent_runs DROP CONSTRAINT inject`)
	if v, err := s.PollCalls(ctx, child, poll); err != nil || v.State != "sealed" {
		t.Fatal(v, err)
	}
	post.Key = "after"
	if _, err := s.SupplementCall(ctx, p, c.ID, post); !errors.Is(err, domain.ErrCallClosed) {
		t.Fatal(err)
	}
	if v, err := s.PollCalls(ctx, child, domain.CallPoll{}); err != nil || v.State != "closed" {
		t.Fatal(v, err)
	}
}

// spec: agent-v2-conversation-runtime/keep-late-questions-in-history
func TestAgentCallLateQuestions(t *testing.T) {
	for _, state := range []string{"sealed", "closed", "workflow"} {
		t.Run(state, func(t *testing.T) {
			s := repo.Runs{Pool: pgtest.Open(t)}
			p, target := callableParent(t, s)
			ctx := t.Context()
			child, late := activeChild(t, s, p, target), activeChild(t, s, p, target)
			question := func(c domain.ChildIdentity) domain.ChildRequest {
				return domain.ChildRequest{ChildIdentity: c, Action: "request_input", Post: domain.CallPost{Key: "ask", Kind: "needs_input", Payload: map[string]any{"question": "which region?"}}}
			}
			q, err := s.ChildMailbox(ctx, question(child))
			if err != nil || q.State != "accepted" || q.Sequence != 1 {
				t.Fatal(q.State, q.Sequence, err)
			}
			finalize := domain.CallPoll{Finalize: true, Seen: []domain.CallQuestion{{ID: child.ID, Sequence: q.Sequence}}}
			check := func(poll domain.CallPoll, want string) {
				t.Helper()
				inbox, err := s.PollCalls(ctx, p, poll)
				if err != nil || inbox.State != want || len(inbox.Results) > 0 {
					t.Fatal(inbox.State, len(inbox.Results), err)
				}
			}
			check(domain.CallPoll{Finalize: true}, "review")
			switch state {
			case "sealed":
				check(finalize, "sealed")
			case "closed":
				if err = s.CloseCallParent(ctx, p); err != nil {
					t.Fatal(err)
				}
			case "workflow":
				pgtest.Exec(t, s.Pool, `UPDATE workflow_runs SET status='succeeded',outputs='{"result":"published"}',finished_at=now(),agent_calls_closed_at=now() WHERE id=$1`, p.WorkflowRun)
			}
			forged := question(late)
			forged.Run = uuid.NewString()
			if _, err = s.ChildMailbox(ctx, forged); err == nil {
				t.Fatal("accepted a different execution")
			}
			for range 2 {
				answer, err := s.ChildMailbox(ctx, question(late))
				if err != nil || answer.State != "closed" || answer.Sequence != 1 {
					t.Fatal("late question", answer.State, answer.Sequence, err)
				}
			}
			if state == "sealed" {
				check(finalize, "sealed")
			}
			check(domain.CallPoll{}, "closed")
			if next, err := s.WaitCall(ctx, p, late.ID, 0, nil); err != nil || next.Kind != "closed" {
				t.Fatal("woke parent", next.Kind, err)
			}
			if _, err := s.SupplementCall(ctx, p, late.ID, domain.CallPost{Key: "late", Kind: "supplement", Payload: "east", Question: 1}); err == nil {
				t.Fatal("sent after termination")
			}
			record, history, err := s.QueryCall(ctx, p, late.ID, 0)
			if err != nil || record.CanSupplement || len(history.Items) != 1 || history.Items[0].Kind != "needs_input" || !strings.Contains(string(history.Items[0].Payload), "which region?") {
				t.Fatal("lost original question", err, history)
			}
			if state == "workflow" {
				var status, output string
				if err := s.Pool.QueryRow(ctx, `SELECT status,outputs::jsonb->>'result' FROM workflow_runs WHERE id=$1`, p.WorkflowRun).Scan(&status, &output); err != nil || status != "succeeded" || output != "published" {
					t.Fatal(status, output, err)
				}
			}
		})
	}
}
