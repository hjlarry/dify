package repo_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func activeChild(t *testing.T, s repo.Runs, p domain.CallParent, target domain.CallTarget) domain.ChildIdentity {
	t.Helper()
	receipt, err := s.AdmitCall(t.Context(), p, admitRequest(t, uuid.NewString(), target, ""), "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	c := domain.ChildIdentity{ID: receipt.ID, Token: uuid.NewString(), Run: uuid.NewString()}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET status='running',output_format='number',dispatch_token=$1,execution_ref=$2 WHERE id=$3`, c.Token, strings.ReplaceAll(c.Run, "-", ""), c.ID)
	return c
}

func TestAgentCallMailbox(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, target := callableParent(t, s)
	c := activeChild(t, s, p, target)
	ctx := t.Context()
	read := domain.ChildRequest{ChildIdentity: c, Action: "read"}
	for _, bad := range []domain.ChildIdentity{{ID: c.ID, Token: uuid.NewString(), Run: c.Run}, {ID: c.ID, Token: c.Token, Run: uuid.NewString()}} {
		if _, err := s.ChildMailbox(ctx, domain.ChildRequest{ChildIdentity: bad, Action: "read"}); !errors.Is(err, domain.ErrCallUnavailable) {
			t.Fatal(err)
		}
	}
	forged := p
	forged.User = uuid.NewString()
	if _, _, err := s.QueryCall(ctx, forged, c.ID, 0); !errors.Is(err, domain.ErrCallUnavailable) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET status='dispatching',execution_ref=NULL WHERE id=$1`, c.ID)
	if m, err := s.ChildMailbox(ctx, read); err != nil || m.State != "pending" {
		t.Fatal(m.State, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET status='running',execution_ref=$1 WHERE id=$2`, c.Run, c.ID)
	ask := func(key string) (domain.ChildMailbox, error) {
		return s.ChildMailbox(ctx, domain.ChildRequest{ChildIdentity: c, Action: "request_input", Post: domain.CallPost{Key: key, Kind: "needs_input", Payload: map[string]any{"question": key, "password": "secret"}}})
	}
	for i, key := range []string{"a", "b", "a"} {
		m, err := ask(key)
		if err != nil || m.State != "accepted" || m.Sequence != int32(1+i%2) || m.Format != "number" {
			t.Fatal(m, err)
		}
	}
	var logged string
	if err := s.Pool.QueryRow(ctx, `SELECT log_payload::text FROM agent_call_messages WHERE call_id=$1 AND sequence=1`, c.ID).Scan(&logged); err != nil || strings.Contains(logged, "secret") {
		t.Fatal(logged, err)
	}
	post := domain.CallPost{Key: "reply", Kind: "supplement", Payload: "answer"}
	send := func(want int32, wantErr error) {
		t.Helper()
		seq, err := s.SupplementCall(ctx, p, c.ID, post)
		if seq != want || !errors.Is(err, wantErr) {
			t.Fatal(seq, err, want, wantErr)
		}
	}
	send(0, domain.ErrCallSequence)
	post.Question = 8
	send(0, domain.ErrCallQuestion)
	post.Question = 2
	send(3, nil)
	send(3, nil)
	post.Question = 1
	send(0, domain.ErrMessageChanged)
	post.Question = 2
	post.Key = "reply2"
	send(0, domain.ErrCallQuestion)
	post.Question = 0
	post.Proactive = true
	send(4, nil)
	post.Key = "missing"
	post.Proactive = false
	post.Payload = nil
	post.Unavailable = true
	send(5, nil)
	send(5, nil)
	post.Key = "late"
	send(0, domain.ErrCallClosed)
	if m, err := s.ChildMailbox(ctx, read); err != nil || m.State != "ready" || len(m.Page.Items) != 3 || m.Page.Items[0].Question != 2 || m.Page.Items[1].Question != 0 ||
		m.Page.Items[2].Question != 1 || !m.Page.Items[2].Unavailable || m.Page.Cursor != 5 {
		t.Fatal(m, err)
	}
	if v, page, err := s.QueryCall(ctx, p, c.ID, 2); err != nil || v.CanSupplement || len(page.Items) != 3 || page.More {
		t.Fatal(v, page, err)
	}
	if m, err := ask("late"); err != nil || m.State != "closed" {
		t.Fatal(m, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET terminal_at=now(),status='succeeded' WHERE id=$1`, c.ID)
	pgtest.Exec(t, s.Pool, `UPDATE agent_call_contexts SET active_call_id=NULL WHERE active_call_id=$1`, c.ID)
	if m, err := s.ChildMailbox(ctx, read); err != nil || m.State != "closed" || len(m.Page.Items) != 0 {
		t.Fatal(m, err)
	}
	post.Key = "missing"
	send(5, nil)
	if _, page, err := s.QueryCall(ctx, p, c.ID, 0); err != nil || len(page.Items) != 6 || page.Items[5].Kind != "needs_input" {
		t.Fatal(err, page)
	}
}

func TestAgentCallMailboxRace(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, target := callableParent(t, s)
	ctx := t.Context()
	for i := range 16 {
		c := activeChild(t, s, p, target)
		r := domain.ChildRequest{ChildIdentity: c, Action: "try_finalize"}
		if i%2 == 1 {
			r.Action = "request_input"
			r.Post = domain.CallPost{Key: "ask", Kind: "needs_input", Payload: "?"}
			m, err := s.ChildMailbox(ctx, r)
			if err != nil || m.Sequence != 1 {
				t.Fatal(m, err)
			}
			r.Action = "expire_input"
			r.Question = 1
		}
		var replyErr, endErr error
		var m domain.ChildMailbox
		var wg sync.WaitGroup
		wg.Go(func() { m, endErr = s.ChildMailbox(ctx, r) })
		wg.Go(func() {
			_, replyErr = s.SupplementCall(ctx, p, c.ID, domain.CallPost{Kind: "supplement", Key: "reply", Payload: "yes"})
		})
		wg.Wait()
		if endErr != nil {
			t.Fatal(endErr)
		}
		switch m.State {
		case "ready":
			if replyErr != nil || r.Action != "expire_input" || len(m.Page.Items) != 1 || m.Page.Items[0].Question != 1 {
				t.Fatal(m, replyErr)
			}
		case "review":
			if replyErr != nil || r.Action != "try_finalize" {
				t.Fatal(m, replyErr)
			}
			r.After = 1
			if m, err := s.ChildMailbox(ctx, r); err != nil || m.State != "sealed" {
				t.Fatal(m, err)
			}
		case "expired", "sealed":
			if !errors.Is(replyErr, domain.ErrCallClosed) {
				t.Fatal("lost accepted reply", m.State, replyErr)
			}
		default:
			t.Fatal(m.State)
		}
		if m, err := s.ChildMailbox(ctx, r); err != nil || m.State == "review" || m.State == "closed" {
			t.Fatal(m, err)
		}
	}
}

func TestAgentCallMailboxCursor(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	ctx := t.Context()
	c := activeChild(t, s, p, tgt)
	var wg sync.WaitGroup
	for i := range 105 {
		wg.Go(func() {
			if _, err := s.SupplementCall(ctx, p, c.ID, domain.CallPost{Kind: "supplement", Key: fmt.Sprint(i % 101), Payload: "a"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	r := domain.ChildRequest{ChildIdentity: c, Action: "read"}
	m, err := s.ChildMailbox(ctx, r)
	if err != nil || !m.Page.More || len(m.Page.Items) != 100 || m.Page.Cursor != 100 {
		t.Fatal(len(m.Page.Items), err)
	}
	r.After = m.Page.Cursor
	m, err = s.ChildMailbox(ctx, r)
	if err != nil || m.Page.More || len(m.Page.Items) != 1 || m.Page.Cursor != 101 {
		t.Fatal(m, err)
	}
	r.Action = "try_finalize"
	r.After = 102
	if _, err = s.ChildMailbox(ctx, r); !errors.Is(err, domain.ErrCallCursor) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE workflow_runs SET stop_requested_at=now() WHERE id=$1`, p.Root)
	r.Action = "read"
	if m, err = s.ChildMailbox(ctx, r); err != nil || m.State != "closed" {
		t.Fatal(m, err)
	}
}
