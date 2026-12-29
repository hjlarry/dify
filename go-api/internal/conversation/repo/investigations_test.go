package repo_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/repo"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestInvestigationQueue(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	s := repo.Store{Pool: pool}
	owner := domain.AgentCaller{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString(), Role: "end-user", Agent: uuid.NewString(), Snapshot: uuid.NewString(), Conversation: uuid.NewString(), Origin: "service-api"}
	control := uuid.NewString()
	at := int64(1)
	job := domain.InvestigationJob{Control: control, AgentSpaceScope: domain.AgentSpaceScope{
		Context:  domain.AgentContext{AgentCaller: owner, Kind: "snapshot", ModeName: "agent_app"},
		Bindings: []knowledge.SpaceBinding{{ID: "docs", Name: "Docs", Control: control}}},
		Report: knowledge.SpaceReport{ID: uuid.NewString(), Query: "private", Status: "completed", Attempts: []knowledge.SpaceAttempt{{Command: "search", Control: control, ID: uuid.NewString(), Started: &at, Elapsed: &at, Outcome: "empty"}}}}
	enqueue := func() {
		t.Helper()
		if err := s.QueueInvestigations(ctx, []domain.InvestigationJob{job}); err != nil {
			t.Fatal(err)
		}
	}
	enqueue()
	enqueue()
	fresh, changed := job, job
	fresh.Report.ID, changed.Report.Answer = uuid.NewString(), "different"
	if err := s.QueueInvestigations(ctx, []domain.InvestigationJob{fresh, changed}); !errors.Is(err, knowledge.ErrInvalidReport) {
		t.Fatal("collision", err)
	}
	var wg sync.WaitGroup
	var claims atomic.Int32
	var first *repo.InvestigationLease
	for range 6 {
		wg.Go(func() {
			c, err := s.ClaimInvestigation(ctx)
			if err != nil {
				t.Error(err)
			}
			if c != nil && claims.Add(1) == 1 {
				first = c
			}
		})
	}
	wg.Wait()
	if claims.Load() != 1 || first.Job.Report.Query != "private" || first.Attempt != 1 {
		t.Fatal("nonexclusive claim", claims.Load())
	}
	expire := func() {
		pgtest.Exec(t, pool, `UPDATE go_agent_investigations SET available_at=now()-interval '1 second' WHERE state IN ('ready','running')`)
	}
	claim := func() *repo.InvestigationLease {
		t.Helper()
		c, err := s.ClaimInvestigation(ctx)
		if err != nil || c == nil {
			t.Fatal("claim", err)
		}
		return c
	}
	check := func(state string, delay int) {
		t.Helper()
		var got string
		var valid bool
		var remaining float64
		err := pool.QueryRow(ctx, `SELECT state,payload IS NOT NULL,EXTRACT(epoch FROM available_at-clock_timestamp())::float8 FROM go_agent_investigations WHERE report_id=$1`, job.Report.ID).Scan(&got, &valid, &remaining)
		if err != nil || got != state || valid != (state == "ready") || remaining > float64(delay) || remaining < float64(delay-4) {
			t.Fatal(err, got, valid, remaining)
		}
	}
	expire()
	second := claim()
	if err := s.SettleInvestigation(ctx, first, "sent"); !errors.Is(err, repo.ErrInvestigationLease) {
		t.Fatal("stale settlement", err)
	}
	if err := s.SettleInvestigation(ctx, second, "sent"); err != nil {
		t.Fatal(err)
	}
	enqueue()
	check("sent", 0)
	if c, err := s.ClaimInvestigation(ctx); c != nil || err != nil {
		t.Fatal("repeated after completion", err)
	}
	job = fresh
	enqueue()
	for _, delay := range []int{30, 60, 120, 0} {
		if err := s.SettleInvestigation(ctx, claim(), "ready"); err != nil {
			t.Fatal(err)
		}
		if delay == 0 {
			check("failed", 0)
		} else {
			check("ready", delay)
			expire()
		}
	}
	job.Report.ID = uuid.NewString()
	enqueue()
	pgtest.Exec(t, pool, `UPDATE go_agent_investigations SET payload='{}'::bytea WHERE state='ready'`)
	if c, err := s.ClaimInvestigation(ctx); c != nil || !errors.Is(err, knowledge.ErrInvalidReport) {
		t.Fatal("consumed corrupt report", err)
	}
	check("rejected", 0)
}
