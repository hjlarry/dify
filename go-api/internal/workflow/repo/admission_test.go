package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type charges struct {
	commercial.CommunityPorts
	denied, lose      bool
	plan              string
	reserved          []commercial.QuotaRequest
	reports, released []commercial.UsageReport
	debits            map[string]int64
}

func (c *charges) Plans(_ context.Context, ids []string) (map[string]string, error) {
	return map[string]string{ids[0]: c.plan}, nil
}
func (c *charges) Reserve(_ context.Context, q commercial.QuotaRequest) (commercial.QuotaCheckResult, error) {
	c.reserved = append(c.reserved, q)
	return commercial.QuotaCheckResult{Allowed: !c.denied, ReservationID: "reservation-" + q.RequestID}, nil
}
func (c *charges) ReportUsage(_ context.Context, r commercial.UsageReport) error {
	c.reports = append(c.reports, r)
	c.debits[r.ReservationID] = r.ActualAmount
	if c.lose {
		c.lose = false
		return context.DeadlineExceeded
	}
	return nil
}
func (c *charges) Release(_ context.Context, r commercial.UsageReport) error {
	c.released = append(c.released, r)
	return nil
}

func TestWorkflowCloudAdmission(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t), DefaultLimit: 1}
	e := execution(t, s)
	c := &charges{denied: true, plan: "sandbox", debits: map[string]int64{}}
	a := usecase.Admission{Store: s, SaaS: c, Cloud: true, MaxActive: 2}
	if err := a.CheckPinned(ctx, e.Owner.Tenant); !errors.Is(err, usecase.ErrPinnedVersion) {
		t.Fatal(err)
	}
	c.plan = "professional"
	if err := a.CheckPinned(ctx, e.Owner.Tenant); err != nil {
		t.Fatal(err)
	}
	if err := a.Schedule(ctx, e); !errors.Is(err, commercial.ErrQuotaExceeded) {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, e.Owner.Principal(), e.Owner.Run); !errors.Is(err, domain.ErrNoRun) {
		t.Fatal(err)
	}
	if len(c.reports) != 0 || len(c.released) != 0 {
		t.Fatal(c)
	}
	c.denied = false
	if err := a.Schedule(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err := a.Schedule(ctx, e); err != nil {
		t.Fatal(err)
	}
	changed := e
	changed.Task = uuid.NewString()
	if err := a.Schedule(ctx, changed); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal(err)
	}
	if len(c.reports) != 1 || len(c.debits) != 1 || len(c.released) != 0 || c.reports[0].Resource != commercial.Workflow || c.reports[0].ActualAmount != 1 || c.reserved[1].RequestID != e.Owner.Run {
		t.Fatal(c)
	}
	j, ok, err := s.Claim(ctx, e.Owner.Run, time.Minute)
	if err != nil || !ok || !j.Admitted || a.Confirm(ctx, j) != nil || len(c.reports) != 1 {
		t.Fatal(ok, err, c)
	}
	next := changed
	next.Owner.Run = uuid.NewString()
	if err := a.Schedule(ctx, next); !errors.Is(err, domain.ErrActiveLimit) {
		t.Fatal(err)
	}
	if len(c.released) != 1 || c.released[0].RunID != next.Owner.Run || c.released[0].ReservationID != "reservation-"+next.Owner.Run || c.released[0].ActualAmount != 0 {
		t.Fatal(c)
	}
	pgtest.Exec(t, s.Pool, "UPDATE apps SET max_active_requests=3 WHERE id=$1", e.Owner.App)
	c.lose = true
	next.Owner.Run = uuid.NewString()
	if err := a.Schedule(ctx, next); err != nil {
		t.Fatal(err)
	}
	if _, ready, err := s.Claim(ctx, next.Owner.Run, time.Minute); err != nil || ready {
		t.Fatal("immediate dispatch with unknown settlement", err)
	}
	expire := func() {
		pgtest.Exec(t, s.Pool, "UPDATE go_workflow_jobs SET available_at=now()-interval '1 second' WHERE run_id=$1", next.Owner.Run)
	}
	expire()
	j, ok, err = s.Claim(ctx, next.Owner.Run, time.Minute)
	if err != nil || !ok || j.Admitted {
		t.Fatal(ok, err)
	}
	if err = a.Confirm(ctx, j); err != nil {
		t.Fatal(err)
	}
	expire()
	j, ok, err = s.Claim(ctx, next.Owner.Run, time.Minute)
	if err != nil || !ok || !j.Admitted || a.Confirm(ctx, j) != nil {
		t.Fatal(ok, err)
	}
	if len(c.debits) != 2 || len(c.reports) != 3 || c.reports[1].ReservationID != c.reports[2].ReservationID || len(c.released) != 1 {
		t.Fatal(c)
	}
	next.Owner.Run, next.Task = uuid.NewString(), uuid.NewString()
	if err := a.Schedule(ctx, next); !errors.Is(err, domain.ErrActiveLimit) {
		t.Fatal("global limit", err)
	}
}
