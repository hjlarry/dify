package repo_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func newForm(o domain.RunOwner, node string) (domain.PendingForm, domain.Submission) {
	d := domain.Delivery{ID: uuid.NewString(), Kind: "webapp", Config: uuid.NewString(), Payload: json.RawMessage(`{"type":"webapp"}`)}
	r := domain.Recipient{ID: uuid.NewString(), Kind: "standalone_web_app", Token: uuid.NewString()[:30], Payload: json.RawMessage(`{"TYPE":"standalone_web_app"}`)}
	d.Recipients = []domain.Recipient{r}
	f := domain.FormRecord{ID: uuid.NewString(), Tenant: o.Tenant, App: o.App, Run: o.Run, Conversation: o.Conversation, Node: node, Status: "waiting", Created: time.Now(), Expires: time.Now().Add(time.Hour), Definition: domain.FormDefinition{Title: "审核", Rendered: "content"}}
	return domain.PendingForm{Record: f, Deliveries: []domain.Delivery{d}}, domain.Submission{Tenant: o.Tenant, App: o.App, Run: o.Run, Form: f.ID, Recipient: r.ID, Token: r.Token, Action: "yes", EndUser: o.User, Data: map[string]any{"note": "ok"}}
}
func suspended(j domain.Job, items ...domain.PendingForm) (domain.Suspension, domain.Completion) {
	row := domain.Pause{ID: uuid.NewString(), Run: j.Owner.Run, Workflow: j.Owner.Workflow, Key: "key/" + uuid.NewString()}
	return domain.Suspension{Pause: row, Forms: items}, domain.Completion{Run: domain.Run{Owner: j.Owner, Task: j.Task, Status: "paused", Steps: 2}, Events: []domain.StreamEvent{sample("workflow_paused")}}
}
func TestFormSubmitOnce(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	j := dispatch(t, s, execution(t, s))
	a, sa := newForm(j.Owner, "a")
	b, sb := newForm(j.Owner, "b")
	pause, end := suspended(j, a, b)
	bad := pause
	bad.Forms = []domain.PendingForm{a, a}
	if err := s.Suspend(ctx, j, bad, end); !errors.Is(err, domain.ErrPause) {
		t.Fatal(err)
	}
	if _, _, err := s.FormByToken(ctx, sa.Token); !errors.Is(err, domain.ErrNoForm) {
		t.Fatal(err)
	}
	if err := s.Suspend(ctx, j, pause, end); err != nil {
		t.Fatal(err)
	}
	if err := s.Suspend(ctx, j, pause, end); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	if r, err := s.Get(ctx, j.Owner.Principal(), j.Owner.Run); err != nil || r.Status != "paused" || r.Finished != nil {
		t.Fatal(r, err)
	}
	if _, ok, err := s.Claim(ctx, j.Owner.Run, time.Minute); err != nil || ok {
		t.Fatal(ok, err)
	}
	f, r, err := s.FormByToken(ctx, sa.Token)
	if err != nil || f.ID != sa.Form || r.ID != sa.Recipient || f.Definition.Title != "审核" || len(f.Recipients) != 0 {
		t.Fatal(f, err)
	}
	for _, x := range []string{"other", sb.Token} {
		invalid := sa
		invalid.Token = x
		if err = s.SubmitForm(ctx, invalid, time.Hour); !errors.Is(err, domain.ErrNoForm) {
			t.Fatal(err)
		}
	}
	if _, err = s.ExecutionForm(ctx, j.Owner, sa.Form, "b"); !errors.Is(err, domain.ErrNoForm) {
		t.Fatal(err)
	}
	ch := make(chan error, 20)
	for range cap(ch) {
		go func() { ch <- s.SubmitForm(ctx, sa, time.Hour) }()
	}
	n := 0
	for range cap(ch) {
		if err = <-ch; err == nil {
			n++
		} else if !errors.Is(err, domain.ErrFormSubmitted) {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatal(n)
	}
	row, err := s.ExecutionForm(ctx, j.Owner, sa.Form, "a")
	if err != nil || row.Data["note"] != "ok" || row.Status != "submitted" || len(row.Recipients) != 1 {
		t.Fatal(row, err)
	}
	next, ok, err := s.Claim(ctx, j.Owner.Run, time.Minute)
	if err != nil || !ok || next.PauseID != pause.Pause.ID {
		t.Fatal(ok, err)
	}
	if restored, err := s.LoadPause(ctx, next); err != nil || restored != pause.Pause {
		t.Fatal(restored, err)
	}
	if _, err = s.LoadPause(ctx, j); !errors.Is(err, domain.ErrPause) {
		t.Fatal(err)
	}
	other := next
	other.PauseID = uuid.NewString()
	if _, err = s.LoadPause(ctx, other); !errors.Is(err, domain.ErrPause) {
		t.Fatal(err)
	}
	// Second branch submitted after the worker saw a waiting form but before it re-paused.
	b.Deliveries = nil
	again, end := suspended(next, b)
	if err = s.SubmitForm(ctx, sb, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err = s.Suspend(ctx, next, again, end); err != nil {
		t.Fatal(err)
	}
	last, ok, err := s.Claim(ctx, j.Owner.Run, time.Minute)
	if err != nil || !ok || last.PauseID != again.Pause.ID {
		t.Fatal(ok, err)
	}
	if _, err = s.LoadPause(ctx, next); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	if err = s.Finish(ctx, last, endOf(last, "succeeded")); err != nil {
		t.Fatal(err)
	}
	if err = s.SubmitForm(ctx, sb, time.Hour); !errors.Is(err, domain.ErrFormSubmitted) {
		t.Fatal(err)
	}
}

func TestFormStopRace(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	e := execution(t, s)
	for range 14 {
		e.Task, e.Owner.Run = uuid.NewString(), uuid.NewString()
		j := dispatch(t, s, e)
		item, sub := newForm(j.Owner, "a")
		p, end := suspended(j, item)
		if err := s.Suspend(ctx, j, p, end); err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() { result <- s.SubmitForm(ctx, sub, time.Hour) }()
		if err := s.Stop(ctx, j.Owner.Principal(), j.Task); err != nil {
			t.Fatal(err)
		}
		submitErr := <-result
		if submitErr != nil && !errors.Is(submitErr, domain.ErrFormExpired) {
			t.Fatal(submitErr)
		}
		f, _, err := s.FormByToken(ctx, sub.Token)
		if err != nil || submitErr == nil && f.Status != "submitted" || submitErr != nil && f.Status != "expired" {
			t.Fatal(f, err)
		}
		stop, ok, err := s.Claim(ctx, j.Owner.Run, time.Minute)
		if err != nil || !ok || !stop.Stopping {
			t.Fatal(ok, err)
		}
		if _, err = s.LoadPause(ctx, stop); !errors.Is(err, domain.ErrStopped) {
			t.Fatal(err)
		}
		if err = s.Finish(ctx, stop, endOf(stop, "stopped")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFormDeadlines(t *testing.T) {
	ctx := t.Context()
	s, e, w := workerSetup(t)
	for _, global := range []bool{false, true} {
		e.Owner.Run, e.Task = uuid.NewString(), uuid.NewString()
		j := dispatch(t, s, e)
		a, sa := newForm(j.Owner, "a")
		b, sb := newForm(j.Owner, "b")
		a.Record.Expires = time.Now().Add(-time.Second)
		if global {
			a.Record.Created = time.Now().Add(-2 * time.Hour)
		}
		p, end := suspended(j, a, b)
		end.Run.Tokens = 41
		end.Run.Exceptions = 2
		end.Run.Elapsed = 1.5
		if err := s.Suspend(ctx, j, p, end); err != nil {
			t.Fatal(err)
		}
		if err := s.SubmitForm(ctx, sa, time.Hour); !errors.Is(err, domain.ErrFormExpired) {
			t.Fatal(err)
		}
		ch := make(chan bool, 12)
		for range cap(ch) {
			go func() {
				ok, err := s.ExpireForms(ctx, time.Hour)
				if err != nil {
					t.Error(err)
				}
				ch <- ok
			}()
		}
		count := 0
		for range cap(ch) {
			if <-ch {
				count++
			}
		}
		if count != 1 {
			t.Fatal(count)
		}
		f, _, err := s.FormByToken(ctx, sa.Token)
		if err != nil {
			t.Fatal(err)
		}
		other, _, err := s.FormByToken(ctx, sb.Token)
		if err != nil {
			t.Fatal(err)
		}
		if global {
			if f.Status != "expired" || other.Status != "expired" {
				t.Fatal(f.Status, other.Status)
			}
			if ok, err := w.RunOnce(ctx, j.Owner.Run); err != nil || !ok {
				t.Fatal(ok, err)
			}
			r, err := s.Get(ctx, j.Owner.Principal(), j.Owner.Run)
			if err != nil || r.Status != "stopped" || r.Error != "Human input global timeout at node a" || r.Steps != 2 || r.Tokens != 41 || r.Elapsed != 1.5 || r.Exceptions != 2 {
				t.Fatal(r, err)
			}
		} else {
			if f.Status != "timeout" || other.Status != "waiting" {
				t.Fatal(f.Status, other.Status)
			}
			next, ok, err := s.Claim(ctx, j.Owner.Run, time.Minute)
			if err != nil || !ok || next.Stopping || next.PauseID != p.Pause.ID {
				t.Fatal(ok, err)
			}
			if err = s.Finish(ctx, next, endOf(next, "failed")); err != nil {
				t.Fatal(err)
			}
			if f, _, err = s.FormByToken(ctx, sb.Token); err != nil || f.Status != "expired" {
				t.Fatal(f.Status, err)
			}
		}
	}
}
