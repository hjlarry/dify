package repo_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestTraceRevisionLock(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	app, err := s.Create(ctx, sc, domain.Metadata{Name: "Monitor", Mode: "workflow"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc.App = app
	provider := "langsmith"
	const original = `{"api_key":"sealed-one"}`
	const next = `{"api_key":"sealed-two"}`
	if err = s.SetTracePolicy(ctx, sc, domain.TracePolicy{CaptureContent: true}, nil); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveTraceConfig(ctx, sc, provider, original, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveTraceConfig(ctx, sc, provider, next, nil, true); !errors.Is(err, domain.ErrTraceExists) {
		t.Fatal("duplicate", err)
	}
	state := func(enabled bool, selected string) {
		t.Helper()
		p, err := s.TracePolicy(ctx, sc)
		if err != nil || p.Enabled != enabled || !p.CaptureContent || p.CaptureAgent || selected == "" && p.Provider != nil || selected != "" && (p.Provider == nil || *p.Provider != selected) {
			t.Fatal("policy", err, p)
		}
	}
	state(false, "")
	read := func() *domain.TraceConfig {
		t.Helper()
		r, err := s.TraceConfig(ctx, sc, provider)
		if err != nil || r == nil || r.ID == "" || r.App != app || r.Provider != provider {
			t.Fatal("revision", err)
		}
		return r
	}
	base := read()
	foreign := sc
	foreign.Tenant = uuid.NewString()
	if _, err = s.TraceConfig(ctx, foreign, provider); !errors.Is(err, domain.ErrConsoleApp) {
		t.Fatal("foreign read", err)
	}
	if err = s.DeleteTraceConfig(ctx, foreign, provider); !errors.Is(err, domain.ErrConsoleApp) {
		t.Fatal("foreign deletion", err)
	}

	// Force the second statement to fail and check that neither the revision
	// nor its selection was committed.
	pgtest.Exec(t, s.Pool, `CREATE FUNCTION deny_trace() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'policy unavailable'; END; $$;
 CREATE TRIGGER deny_trace BEFORE UPDATE OF tracing ON apps FOR EACH ROW EXECUTE FUNCTION deny_trace()`)
	if err = s.SaveTraceConfig(ctx, sc, provider, next, base, true); err == nil {
		t.Fatal("update should fail")
	}
	pgtest.Exec(t, s.Pool, "DROP TRIGGER deny_trace ON apps")
	if read().Encrypted != base.Encrypted {
		t.Fatal("partial configuration update")
	}
	state(false, "")

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { errs[i] = s.SaveTraceConfig(ctx, sc, provider, next, base, true) })
	}
	wg.Wait()
	committed := 0
	for _, e := range errs {
		if e == nil {
			committed++
		} else if !errors.Is(e, domain.ErrTraceConflict) {
			t.Fatal(e)
		}
	}
	if committed != 1 {
		t.Fatal("revision winners", committed)
	}
	state(true, provider)
	enabled := domain.TracePolicy{Enabled: true, Provider: &provider, CaptureContent: true}
	if err = s.SetTracePolicy(ctx, sc, enabled, base); !errors.Is(err, domain.ErrTraceConflict) {
		t.Fatal("enabled stale revision", err)
	}
	if err = s.SaveTraceConfig(ctx, sc, "langfuse", `{}`, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteTraceConfig(ctx, sc, "langfuse"); err != nil {
		t.Fatal(err)
	}
	state(true, provider)
	latest := read()
	pgtest.Exec(t, s.Pool, "UPDATE trace_app_config SET is_active=false WHERE app_id=$1", app)
	if err = s.SetTracePolicy(ctx, sc, enabled, latest); !errors.Is(err, domain.ErrTraceConflict) {
		t.Fatal("concurrent disable", err)
	}
	if err = s.SetTracePolicy(ctx, sc, enabled, read()); !errors.Is(err, domain.ErrTraceMissing) {
		t.Fatal("inactive revision", err)
	}
	if err = s.SaveTraceConfig(ctx, sc, provider, next, read(), true); err != nil || !read().Active {
		t.Fatal("reactivation", err)
	}
	if err = s.DeleteTraceConfig(ctx, sc, provider); err != nil {
		t.Fatal(err)
	}
	state(false, "")
	if err = s.DeleteTraceConfig(ctx, sc, provider); !errors.Is(err, domain.ErrTraceMissing) {
		t.Fatal("missing config", err)
	}
	if err = s.SaveTraceConfig(ctx, sc, provider, next, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = s.SetTracePolicy(ctx, sc, enabled, latest); !errors.Is(err, domain.ErrTraceConflict) {
		t.Fatal("stale revision after recreation", err)
	}
	if err = s.SetTracePolicy(ctx, sc, enabled, read()); err != nil {
		t.Fatal(err)
	}
	state(true, provider)
}
