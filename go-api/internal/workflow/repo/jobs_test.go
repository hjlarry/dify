package repo_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func execution(t *testing.T, s repo.Runs) domain.Execution {
	t.Helper()
	db, ctx := s.Pool, t.Context()
	o := domain.RunOwner{Tenant: uuid.NewString(), App: uuid.NewString(), Run: uuid.NewString(), Workflow: uuid.NewString(), User: uuid.NewString(), Role: "end-user", Mode: "workflow"}
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES ($1,$2,$3,'Workflow','workflow',true,true)`, o.App, o.Tenant, o.Workflow)
	pgtest.Exec(t, db, `INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES ($1,$2,$3,$4,'workflow','pinned','{"id":"v1"}','{}',now())`, o.Workflow, o.Tenant, o.App, uuid.NewString())
	pgtest.Exec(t, db, `INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'service_api','client-id')`, o.User, o.Tenant, o.App)
	v, err := s.Definition(ctx, domain.Target{Principal: o.Principal()})
	if err != nil {
		t.Fatal(err)
	}
	return domain.Execution{Owner: o, Session: "client-id", Definition: v, Task: uuid.NewString(), Origin: "service-api", Trigger: "app-run", Inputs: json.RawMessage(`{"n":42}`)}
}

// Release checks compare run creation and draft updates on the database clock.
// Rounding to the legacy whole-second default can move a run across either edit.
func TestRunCreationTime(t *testing.T) {
	pool, ctx := pgtest.Open(t), t.Context()
	api := repo.Runs{Pool: pool}
	e := execution(t, api)
	var before time.Time
	if err := pool.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := api.Schedule(ctx, e, 0); err != nil {
		t.Fatal(err)
	}
	var created, after time.Time
	if err := pool.QueryRow(ctx, "SELECT created_at AT TIME ZONE 'UTC',clock_timestamp() FROM workflow_runs WHERE id=$1", e.Owner.Run).Scan(&created, &after); err != nil {
		t.Fatal(err)
	}
	if created.Before(before) || created.After(after) {
		t.Fatalf("run created at %v, outside [%v, %v]", created, before, after)
	}
}

func TestExecutionLeasesAndOwnership(t *testing.T) {
	pool, ctx := pgtest.Open(t), t.Context()
	api, worker := repo.Runs{Pool: pool}, repo.Runs{Pool: pool}
	e := execution(t, api)
	o, p := e.Owner, e.Owner.Principal()
	foreign := p
	foreign.User = uuid.NewString()
	if _, err := api.Definition(ctx, domain.Target{Principal: foreign}); !errors.Is(err, domain.ErrNoWorkflow) {
		t.Fatal(err)
	}
	changed := e
	changed.Definition.Graph = "{}"
	if err := api.Schedule(ctx, changed, 0); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal(err)
	}
	if err := api.Schedule(ctx, e, 0); err != nil {
		t.Fatal(err)
	}
	if err := api.Schedule(ctx, e, 0); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal(err)
	}
	if row, err := api.Get(ctx, p, o.Run); err != nil || row.Status != "scheduled" || row.Task != e.Task || row.Owner != o {
		t.Fatal(row, err)
	}
	pgtest.Exec(t, pool, `UPDATE apps SET workflow_id=$1 WHERE id=$2`, uuid.NewString(), o.App)
	ch := make(chan domain.Job, 12)
	for range cap(ch) {
		go func() {
			j, ok, err := worker.Claim(ctx, o.Run, time.Minute)
			if err != nil || ok != (j.Lease != "") {
				t.Error("claim", err)
			}
			ch <- j
		}()
	}
	var winner domain.Job
	for range cap(ch) {
		j := <-ch
		if j.Lease != "" {
			if winner.Lease != "" {
				t.Fatal("duplicate claim")
			}
			winner = j
		}
	}
	if winner.Attempt != 1 || !reflect.DeepEqual(winner.Execution, e) {
		t.Fatal("wrong publication", winner)
	}
	if err := worker.Renew(ctx, winner, time.Minute); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, pool, `UPDATE go_workflow_jobs SET available_at=now()-interval '1 second' WHERE run_id=$1`, o.Run)
	if err := worker.Renew(ctx, winner, time.Minute); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	other, ok, err := api.Claim(ctx, "", time.Minute)
	if err != nil || !ok || winner.Lease == other.Lease || other.Attempt != 2 || !reflect.DeepEqual(other.Execution, e) {
		t.Fatal(other, err)
	}
	if err = worker.Renew(ctx, winner, time.Minute); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	if _, err = api.Get(ctx, foreign, o.Run); !errors.Is(err, domain.ErrNoRun) {
		t.Fatal(err)
	}
	if err = api.Stop(ctx, foreign, e.Task); !errors.Is(err, domain.ErrNoRun) {
		t.Fatal(err)
	}
	if err = worker.Renew(ctx, other, time.Minute); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = api.Stop(ctx, p, e.Task); err != nil {
			t.Fatal(err)
		}
	}
	if err = worker.Renew(ctx, other, time.Minute); !errors.Is(err, domain.ErrStopped) {
		t.Fatal(err)
	}
	if row, err := api.Get(ctx, p, o.Run); err != nil || !row.Stopping || row.Status != "running" {
		t.Fatal(row, err)
	}
}
func TestConcurrentExecutionAdmission(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	e := execution(t, s)
	pgtest.Exec(t, s.Pool, "UPDATE apps SET max_active_requests=2 WHERE id=$1", e.Owner.App)
	ctx := t.Context()
	results := make(chan error, 12)
	for range cap(results) {
		go func(x domain.Execution) {
			x.Task, x.Owner.Run = uuid.NewString(), uuid.NewString()
			results <- s.Schedule(ctx, x, 10)
		}(e)
	}
	admitted := 0
	for range cap(results) {
		if err := <-results; err == nil {
			admitted++
		} else if !errors.Is(err, domain.ErrActiveLimit) {
			t.Fatal(err)
		}
	}
	if admitted != 2 {
		t.Fatal(admitted)
	}
}

func TestGuestRunReferences(t *testing.T) {
	pool, ctx := pgtest.Open(t), t.Context()
	api, worker := repo.Runs{Pool: pool}, repo.Runs{Pool: pool}
	e := execution(t, api)
	o, id := e.Owner, uuid.NewString()
	e.Connections = &connection.Execution{Guest: o.Guest(), Workflow: o.Workflow, Revision: uuid.NewString(), Selections: []connection.Binding{{Node: "tool", Provider: "org/demo/search", ID: id}}}
	if e.Valid() {
		t.Fatal("service key accepted Web authorization")
	}
	e.Origin = "web-app"
	if err := api.Schedule(ctx, e, 0); !errors.Is(err, connection.ErrIdentity) {
		t.Fatal("non-browser accepted", err)
	}
	pgtest.Exec(t, pool, `UPDATE end_users SET type='browser' WHERE id=$1`, o.User)
	if err := api.Schedule(ctx, e, 0); !errors.Is(err, connection.ErrConflict) {
		t.Fatal("missing selection", err)
	}
	pgtest.Exec(t, pool, `INSERT INTO end_user_connections(id,tenant_id,end_user_id,provider,credential_type,name,encrypted_credentials,status)
 VALUES($1,$2,$3,'org/demo/search','api-key','My key','opaque-key-material','connected')`, id, o.Tenant, o.User)
	if err := api.Schedule(ctx, e, 0); err != nil {
		t.Fatal(err)
	}
	j, found, err := worker.Claim(ctx, o.Run, time.Minute)
	if err != nil || !found || !reflect.DeepEqual(j.Connections, e.Connections) {
		t.Fatal("queue handoff", err)
	}
	if err = worker.ValidateGuestRun(ctx, j.Execution); err != nil {
		t.Fatal(err)
	}
	var data string
	if err = pool.QueryRow(ctx, `SELECT connection_context FROM workflow_runs WHERE id=$1`, o.Run).Scan(&data); err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if json.Unmarshal([]byte(data), &fields) != nil || len(fields) != 7 || fields["account_id"] != nil || len(fields["selections"].([]any)[0].(map[string]any)) != 3 {
		t.Fatal("unexpected connection context")
	}
	wrong := *j.Connections
	wrong.Revision = uuid.NewString()
	copy := j.Execution
	copy.Connections = &wrong
	if err = worker.ValidateGuestRun(ctx, copy); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal("mismatched persisted revision", err)
	}
	wrong.User = uuid.NewString()
	if copy.Valid() {
		t.Fatal("mismatched principal")
	}
	pgtest.Exec(t, pool, `UPDATE end_user_connections SET status='invalid' WHERE id=$1`, id)
	if err = worker.ValidateGuestRun(ctx, j.Execution); !errors.Is(err, connection.ErrConflict) {
		t.Fatal("revoked", err)
	}
}
