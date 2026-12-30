package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestTraceFreezeRace(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	app, err := s.Create(ctx, sc, domain.Metadata{Name: "GPT", Mode: "workflow"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc.App = app
	id := uuid.NewString
	source := domain.TraceOrigin{Tenant: sc.Tenant, App: app, Kind: "workflow", Source: id(), Session: "original"}
	if _, err := s.FreezeTrace(ctx, source); !errors.Is(err, domain.ErrTraceSource) {
		t.Fatal(err)
	}
	add := func() {
		t.Helper()
		pgtest.Exec(t, s.Pool, `INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
 VALUES($1,$2,$3,gen_random_uuid(),'workflow','app-run','one','running','account',$4)`, source.Source, sc.Tenant, app, sc.Account)
	}
	add()
	off, err := s.FreezeTrace(ctx, source)
	if err != nil || off.State != "not_collected" || off.Agent {
		t.Fatal(off, err)
	}
	const frozen = `{"api_key":"encrypted"}`
	if err = s.SaveTraceConfig(ctx, sc, "langsmith", frozen, nil, true); err != nil {
		t.Fatal(err)
	}
	disabled, err := s.FreezeTrace(ctx, source)
	if err != nil || disabled.Ref != off.Ref || disabled.State != "not_collected" {
		t.Fatal("changed after enable", err)
	}
	source.Source = id()
	add()
	results := make(chan domain.TraceSnapshot, 8)
	for range cap(results) {
		go func() {
			r, err := s.FreezeTrace(ctx, source)
			if err != nil {
				t.Error(err)
			}
			results <- r
		}()
	}
	var saved domain.TraceSnapshot
	for i := range cap(results) {
		got := <-results
		if i == 0 {
			saved = got
		}
		if got.Ref != saved.Ref || got.TraceID != saved.TraceID || got.Revision != saved.Revision || !got.Agent || string(got.Config) != frozen {
			t.Fatal("inconsistent snapshot", i)
		}
	}
	if err = s.DeleteTraceConfig(ctx, sc, "langsmith"); err != nil {
		t.Fatal(err)
	}
	source.Session = "new"
	same, err := s.FreezeTrace(ctx, source)
	if err != nil || same.Ref != saved.Ref || same.Session != "original" || string(same.Config) != frozen {
		t.Fatal(err)
	}
	attempt := domain.TraceAttempt{Agent: id(), Node: id(), Attempt: 2}
	open := func(a domain.TraceAttempt) (domain.TraceInvocation, error) {
		_, v, e := s.OpenTraceInvocation(ctx, sc.Tenant, saved.Ref.ID, a)
		return v, e
	}
	calls := make(chan domain.TraceInvocation, 8)
	for range cap(calls) {
		go func() {
			v, e := open(attempt)
			if e != nil {
				t.Error(e)
			}
			calls <- v
		}()
	}
	var first domain.TraceInvocation
	for i := range cap(calls) {
		got := <-calls
		if i == 0 {
			first = got
		}
		if got != first || got.ID == "" || got.Parent != domain.TraceSpanID(attempt.Node) {
			t.Fatal(got)
		}
	}
	attempt.Agent = id()
	if _, err := open(attempt); !errors.Is(err, domain.ErrInvocationConflict) {
		t.Fatal("substitution", err)
	}
	nested := domain.TraceAttempt{Parent: id(), Agent: id(), Call: id()}
	if _, err := open(nested); !errors.Is(err, domain.ErrTraceParent) {
		t.Fatal(err)
	}
	nested.Parent = first.ID
	child, err := open(nested)
	if err != nil || child.Parent != first.Span || child.Call != nested.Call {
		t.Fatal(child, err)
	}
	if _, _, err := s.OpenTraceInvocation(ctx, id(), saved.Ref.ID, nested); !errors.Is(err, domain.ErrTraceRunMissing) {
		t.Fatal("foreign", err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE application_trace_runs SET state='exporting' WHERE id=$1`, saved.Ref.ID)
	if _, err := open(nested); !errors.Is(err, domain.ErrTraceClosed) {
		t.Fatal(err)
	}
}
