package repo_test

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"testing"
	"time"

	"github.com/google/uuid"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func workerSetup(t *testing.T) (repo.Runs, domain.Execution, usecase.Worker) {
	t.Helper()
	pg := pgtest.Open(t)
	s := repo.Runs{Pool: pg}
	e := execution(t, s)
	e.Definition.Graph = `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"t","data":{"type":"tool","title":"Action"}},{"id":"end","data":{"type":"end","outputs":[{"variable":"reply","value_selector":["t","text"]}]}}],"edges":[{"source":"s","target":"t"},{"source":"t","target":"end"}]}`
	pgtest.Exec(t, pg, "UPDATE workflows SET graph=$1 WHERE id=$2", e.Definition.Graph, e.Owner.Workflow)
	keys := crypto.CredentialKeys{Root: t.TempDir()}
	public, err := keys.Create(t.Context(), e.Owner.Tenant, false)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, pg, "INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'Test',$2)", e.Owner.Tenant, public)
	svc, client, err := provider.Register(nil, &db.Connections{PG: pg}, &accounts.Console{Config: config.Config{Console: config.Console{StoragePath: keys.Root}, PluginDaemonKey: "fixture", PluginDaemonURL: "http://localhost/inner/", PluginDaemonTimeout: time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return s, e, usecase.Worker{Store: s, Vault: svc.Vault, Lease: time.Second}
}

func program(call engine.Executor, limit time.Duration) func(context.Context, domain.Job) (usecase.Program, error) {
	return func(ctx context.Context, j domain.Job) (usecase.Program, error) {
		plan, err := workflow.Compiler().Compile([]byte(j.Definition.Graph), "")
		if err != nil {
			return usecase.Program{}, err
		}
		run := nodes.Runtime{Owner: j.Owner}.Engine()
		run.Registry[engine.Key{Type: "tool", Version: "1"}] = call
		run.MaxTime = limit
		vars := engine.NewPool()
		secret, _ := engine.Typed(engine.Secret, "never-visible-key")
		if err = vars.Set(engine.Selector{"env", "key"}, secret); err != nil {
			return usecase.Program{}, err
		}
		return usecase.Program{Plan: plan, Engine: run, Variables: vars}, nil
	}
}

func requireTerminal(t *testing.T, s repo.Runs, e domain.Execution, status string) domain.Run {
	t.Helper()
	ctx := t.Context()
	row, err := s.Get(ctx, e.Owner.Principal(), e.Owner.Run)
	if err != nil || row.Status != status || row.Finished == nil || row.Task != e.Task || row.Owner != e.Owner {
		t.Fatal(row, err)
	}
	events, err := s.Events(ctx, e.Owner.Principal(), e.Owner.Run, 0, 100)
	if err != nil || len(events) == 0 || events[len(events)-1].Kind != "workflow_finished" {
		t.Fatal(len(events), err)
	}
	var started, finished int
	for i, ev := range events {
		if bytes.Contains(ev.Body, []byte("never-visible-key")) || ev.Sequence != int64(i+1) {
			t.Fatal("stream gap or exposed secret", i)
		}
		switch ev.Kind {
		case "workflow_started":
			started++
		case "workflow_finished":
			finished++
		}
	}
	if started > 1 || finished != 1 {
		t.Fatal(started, finished)
	}
	var running int
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM workflow_node_executions WHERE workflow_run_id=$1 AND status='running'", e.Owner.Run).Scan(&running); err != nil || running != 0 {
		t.Fatal(running, err)
	}
	return row
}

func TestRunPersistenceAndCancellation(t *testing.T) {
	ctx := t.Context()
	s, e, w := workerSetup(t)
	other := repo.Runs{Pool: s.Pool}
	for _, how := range []string{"disconnect", "stop", "timeout", "before-claim"} {
		t.Run(how, func(t *testing.T) {
			e.Task, e.Owner.Run = uuid.NewString(), uuid.NewString()
			if err := s.Schedule(ctx, e, 0); err != nil {
				t.Fatal(err)
			}
			entered, resume := make(chan struct{}), make(chan struct{})
			limit := 10 * time.Second
			if how == "timeout" {
				limit = 150 * time.Millisecond
			}
			w.Prepare = program(func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
				close(entered)
				select {
				case <-ctx.Done():
					return engine.Result{}, ctx.Err()
				case <-resume:
					return engine.Result{Outputs: engine.Fields{"text": "done"}, Usage: engine.Usage{Total: 13}}, nil
				}
			}, limit)
			if how == "before-claim" {
				if err := other.Stop(ctx, e.Owner.Principal(), e.Task); err != nil {
					t.Fatal(err)
				}
				if ok, err := w.RunOnce(ctx, ""); !ok || err != nil {
					t.Fatal(ok, err)
				}
				requireTerminal(t, s, e, "stopped")
				return
			}
			done := make(chan error, 1)
			go func() {
				ok, err := w.RunOnce(ctx, e.Owner.Run)
				if !ok && err == nil {
					err = errors.New("no task claimed")
				}
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("never entered")
			}
			if ok, err := w.RunOnce(ctx, e.Owner.Run); ok || err != nil {
				t.Fatal(ok, err)
			}
			status := "stopped"
			switch how {
			case "disconnect":
				observer, cancel := context.WithCancel(ctx)
				events, err := other.Events(observer, e.Owner.Principal(), e.Owner.Run, 0, 1)
				cancel()
				if len(events) != 1 || err != nil || events[0].Kind != "workflow_started" {
					t.Fatal(err)
				}
				status = "succeeded"
				close(resume)
			case "stop":
				if err := other.Stop(ctx, e.Owner.Principal(), e.Task); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("did not stop")
			}
			row := requireTerminal(t, s, e, status)
			if how == "disconnect" && (row.Steps != 3 || row.Tokens != 13 || string(row.Outputs) != `{"reply":"done"}`) {
				t.Fatal(row)
			}
			if how == "timeout" && !strings.Contains(row.Error, "Maximum execution time") {
				t.Fatal(row.Error)
			}
		})
	}
}

// Simulate losing the process after PostgreSQL commits but before the
// dispatcher receives the acknowledgement.
type interrupted struct {
	repo.Runs
	remaining int
	cancel    context.CancelFunc
}

func (s *interrupted) RecordBatch(ctx context.Context, j domain.Job, batch []domain.Change) error {
	if err := s.Runs.RecordBatch(ctx, j, batch); err != nil {
		return err
	}
	for _, c := range batch {
		if len(c.Progress) > 0 {
			s.remaining--
			if s.remaining == 0 {
				s.cancel()
				return context.Canceled
			}
		}
	}
	return nil
}
func TestWorkerRedelivery(t *testing.T) {
	s, e, w := workerSetup(t)
	ctx := t.Context()
	for i, name := range []string{"in-flight", "before-call", "after-call", "before-terminal"} {
		t.Run(name, func(t *testing.T) {
			e.Task, e.Owner.Run = uuid.NewString(), uuid.NewString()
			original := e.Definition.Graph
			pgtest.Exec(t, s.Pool, "UPDATE workflows SET graph=$1 WHERE id=$2", original, e.Owner.Workflow)
			if err := s.Schedule(ctx, e, 1); err != nil {
				t.Fatal(err)
			}
			process, cancel := context.WithCancel(ctx)
			defer cancel()
			calls := 0
			w.Prepare = program(func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
				calls++
				if i == 0 {
					cancel()
					return engine.Result{}, ctx.Err()
				}
				if in.RunID != e.Owner.Run {
					t.Error("lost run identity")
				}
				if err := emit(engine.Chunk{Selector: engine.Selector{"t", "text"}, Text: "one", Final: true}); err != nil {
					return engine.Result{}, err
				}
				return engine.Result{Outputs: engine.Fields{"text": "one"}, Usage: engine.Usage{Total: 8}}, nil
			}, time.Minute)
			first := w
			first.Store = &interrupted{Runs: s, remaining: i, cancel: cancel}
			if ok, err := first.RunOnce(process, e.Owner.Run); !ok || !errors.Is(err, context.Canceled) {
				t.Fatal(ok, err)
			}
			var data []byte
			var unsafe bool
			if err := s.Pool.QueryRow(ctx, "SELECT checkpoint,effect_pending FROM go_workflow_jobs WHERE run_id=$1", e.Owner.Run).Scan(&data, &unsafe); err != nil || len(data) == 0 || bytes.Contains(data, []byte("never-visible-key")) || bytes.Contains(data, []byte(e.Owner.Run)) || unsafe != (i == 0) {
				t.Fatalf("checkpoint %d, effect %v: %v", len(data), unsafe, err)
			}
			pgtest.Exec(t, s.Pool, "UPDATE workflows SET graph='{}' WHERE id=$1", e.Owner.Workflow)
			pgtest.Exec(t, s.Pool, "UPDATE go_workflow_jobs SET available_at=now()-interval '1 second' WHERE run_id=$1", e.Owner.Run)
			next := w
			next.Store = repo.Runs{Pool: s.Pool}
			if ok, err := next.RunOnce(ctx, ""); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if ok, err := w.RunOnce(ctx, e.Owner.Run); ok || err != nil || calls != 1 {
				t.Fatal(ok, err, calls)
			}
			if i == 0 {
				row := requireTerminal(t, s, e, "failed")
				if row.Error != domain.ErrUncertain.Error() {
					t.Fatal(row.Error)
				}
				return
			}
			row := requireTerminal(t, s, e, "succeeded")
			if string(row.Outputs) != `{"reply":"one"}` || row.Steps != 3 || row.Tokens != 8 {
				t.Fatal(row)
			}
			var logs, nodes, attempt int
			err := s.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM workflow_app_logs WHERE workflow_run_id=$1),
                (SELECT count(*) FROM workflow_node_executions WHERE workflow_run_id=$1),attempt FROM go_workflow_jobs WHERE run_id=$1 AND checkpoint IS NULL`, e.Owner.Run).Scan(&logs, &nodes, &attempt)
			if err != nil || logs != 1 || nodes != 3 || attempt != 2 {
				t.Fatal(logs, nodes, attempt, err)
			}
		})
	}
}

func TestWorkerMissingAuthority(t *testing.T) {
	ctx := t.Context()
	s, e, w := workerSetup(t)
	w.Prepare = program(func(context.Context, engine.Invocation, engine.Emit) (engine.Result, error) {
		t.Error("dispatched an action without durable, authorized state")
		return engine.Result{}, nil
	}, time.Minute)
	if err := s.Schedule(ctx, e, 1); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE tenants SET encrypt_public_key=NULL WHERE id=$1", e.Owner.Tenant)
	if ok, err := w.RunOnce(ctx, e.Owner.Run); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if row := requireTerminal(t, s, e, "failed"); !strings.Contains(row.Error, "protect") {
		t.Fatal(row.Error)
	}
	e.Owner.Run, e.Task = uuid.NewString(), uuid.NewString()
	if err := s.Schedule(ctx, e, 1); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE apps SET status='disabled' WHERE id=$1", e.Owner.App)
	if ok, err := w.RunOnce(ctx, e.Owner.Run); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if row := requireTerminal(t, s, e, "failed"); !strings.Contains(row.Error, "original caller") {
		t.Fatal(row.Error)
	}
}

func TestWorkerDrainsInFlightTask(t *testing.T) {
	ctx := t.Context()
	s, e, w := workerSetup(t)
	if err := s.Schedule(ctx, e, 0); err != nil {
		t.Fatal(err)
	}
	second := e
	second.Owner.Run, second.Task = uuid.NewString(), uuid.NewString()
	if err := s.Schedule(ctx, second, 0); err != nil {
		t.Fatal(err)
	}
	before, after := make(chan struct{}), make(chan struct{})
	w.Drain = time.Second
	w.Prepare = program(func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		close(before)
		select {
		case <-ctx.Done():
			return engine.Result{}, ctx.Err()
		case <-after:
		}
		return engine.Result{Outputs: engine.Fields{"text": "saved"}}, nil
	}, time.Minute)
	work, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- w.Run(work) }()
	select {
	case <-before:
	case <-time.After(3 * time.Second):
		t.Fatal("no claim")
	}
	stop()
	close(after)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("drain did not return")
	}
	requireTerminal(t, s, e, "succeeded")
	if row, err := s.Get(ctx, second.Owner.Principal(), second.Owner.Run); err != nil || row.Status != "scheduled" {
		t.Fatal(row.Status, err)
	}
}
