package repo_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func delegatedParent(t *testing.T, s repo.Runs, p domain.CallParent, c domain.ChildIdentity) (domain.CallParent, domain.CallTarget) {
	t.Helper()
	target := domain.CallTarget{Kind: "dify", ID: uuid.NewString()}
	cfg := domain.CallConfig{Snapshot: uuid.NewString(), Targets: []domain.CallTarget{target}, Uploads: []string{}}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET snapshot_id=$1 WHERE id=$2`, cfg.Snapshot, c.ID)
	d := domain.CallPermit{Parent: p, ID: c.ID, Token: c.Token}
	app := uuid.NewString()
	bad := cfg
	bad.Snapshot = uuid.NewString()
	if _, err := s.RegisterChildParent(t.Context(), d, app, bad); !errors.Is(err, domain.ErrCallPin) {
		t.Fatal(err)
	}
	next, err := s.RegisterChildParent(t.Context(), d, app, cfg)
	if err != nil || next.App != app || next.Root != p.Root || next.User != p.User || next.ID != c.ID || next.Deadline.After(p.Deadline) {
		t.Fatal(next, err)
	}
	next, err = s.BindCallRun(t.Context(), next.ID, c.Run)
	if err != nil {
		t.Fatal(err)
	}
	return next, target
}

func TestAgentCallSubtreeStop(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	ctx := t.Context()
	a, b := activeChild(t, s, p, tgt), activeChild(t, s, p, tgt)
	child, sub := delegatedParent(t, s, p, a)
	grandchild := activeChild(t, s, child, sub)
	pending, err := s.AdmitCall(ctx, child, admitRequest(t, "pending", sub, ""), "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.StopCall(ctx, p, grandchild.ID, "stop_requested"); !errors.Is(err, domain.ErrCallUnavailable) {
		t.Fatal("indirect stop", err)
	}
	var wg sync.WaitGroup
	next := admitRequest(t, "racing", sub, "")
	var admitted domain.CallReceipt
	var stopErr, admitErr error
	wg.Go(func() { stopErr = s.StopCall(ctx, p, a.ID, "deadline_exceeded") })
	wg.Go(func() { admitted, admitErr = s.AdmitCall(ctx, child, next, "", time.Minute) })
	wg.Wait()
	if stopErr != nil || admitErr != nil && !errors.Is(admitErr, domain.ErrCallInactive) {
		t.Fatal(stopErr, admitErr)
	}
	ids, err := s.RequestCallStop(ctx, p, a.ID, "stop_requested")
	if err != nil || len(ids) != 2 || ids[0] != a.ID || ids[1] != grandchild.ID {
		t.Fatal("stop intent included completed calls or unrelated branches", ids, err)
	}
	query := func(owner domain.CallParent, id string) domain.CallRecord {
		t.Helper()
		v, _, err := s.QueryCall(ctx, owner, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, v := range []domain.CallRecord{query(p, a.ID), query(child, grandchild.ID)} {
		if v.Status != "running" || v.StopRequested.IsZero() || !v.StopConfirmed.IsZero() || v.CanSupplement || v.StopReason != "deadline_exceeded" || v.WaitReason != v.StopReason {
			t.Fatal(v)
		}
	}
	for _, id := range []string{pending.ID, admitted.ID} {
		if id == "" {
			continue
		}
		v := query(child, id)
		if v.Status != "not_executed" || v.Terminal.IsZero() || v.Reason != "stop_requested" || v.CanSupplement {
			t.Fatal(v)
		}
	}
	if v := query(p, b.ID); !v.CanSupplement || !v.StopRequested.IsZero() {
		t.Fatal("unrelated sibling", v)
	}
	if _, err = s.AdmitCall(ctx, child, admitRequest(t, "late", sub, ""), "", time.Minute); !errors.Is(err, domain.ErrCallInactive) {
		t.Fatal(err)
	}
	if _, err = s.RegisterChildParent(ctx, domain.CallPermit{Parent: p, ID: a.ID, Token: a.Token}, child.App, child.Config); !errors.Is(err, domain.ErrCallInactive) {
		t.Fatal(err)
	}
	var task string
	if err = s.Pool.QueryRow(ctx, `SELECT task_id::text FROM workflow_runs WHERE id=$1`, p.Root).Scan(&task); err != nil {
		t.Fatal(err)
	}
	if err = s.Stop(ctx, p.Principal, task); err != nil {
		t.Fatal(err)
	}
	if v := query(p, b.ID); v.StopReason != "workflow_ended" || v.CanSupplement {
		t.Fatal(v)
	}
	if v := query(p, a.ID); v.StopReason != "deadline_exceeded" {
		t.Fatal(v)
	}
	if _, err = s.AdmitCall(ctx, p, admitRequest(t, "after", tgt, ""), "", time.Minute); !errors.Is(err, domain.ErrCallInactive) {
		t.Fatal(err)
	}
}

func TestAgentCallAppStop(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	p.Surface, p.ID, p.Task, p.Conversation = "agent_app", uuid.NewString(), uuid.NewString(), uuid.NewString()
	p.Root, p.WorkflowRun, p.Execution, p.Native = p.ID, "", "", ""
	ctx := t.Context()
	p, err := s.RegisterCallParent(ctx, p, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	a := activeChild(t, s, p, tgt)
	for _, field := range []string{"tenant", "app", "actor", "role", "task", "actual"} {
		who, task := p.Principal, p.Task
		switch field {
		case "tenant":
			who.Tenant = uuid.NewString()
		case "app":
			who.App = uuid.NewString()
		case "actor":
			who.User = uuid.NewString()
		case "role":
			who.Role = "account"
		case "task":
			task = uuid.NewString()
		}
		if err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error { return s.CloseAgentTask(ctx, tx, who, task) }); err != nil {
			t.Fatal(err)
		}
		if v, _, err := s.QueryCall(ctx, p, a.ID, 0); err != nil || (v.StopReason == "app_stopped") != (field == "actual") {
			t.Fatal(field, v, err)
		}
	}
	if err = s.CloseCallParent(ctx, p); err != nil {
		t.Fatal(err)
	}
	if v, _, err := s.QueryCall(ctx, p, a.ID, 0); err != nil || v.StopReason != "app_stopped" {
		t.Fatal(v, err)
	}
}
