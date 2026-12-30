package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/guestaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type Runs struct {
	Pool         *pgxpool.Pool
	DefaultLimit int
	beginMessage func(context.Context, *sqlc.Queries) error
}

func noRow(err, kind error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return kind
	}
	return err
}
func expectOne(n int64, err error) error {
	if err == nil && n != 1 {
		return domain.ErrRunConflict
	}
	return err
}

func (s Runs) Definition(ctx context.Context, t domain.Target) (domain.Version, error) {
	if s.Pool == nil || !t.Valid() || t.Workflow != "" && (t.Draft || uuid.Validate(t.Workflow) != nil) {
		return domain.Version{}, domain.ErrNoWorkflow
	}
	return definition(ctx, sqlc.New(s.Pool), t)
}
func definition(ctx context.Context, q *sqlc.Queries, t domain.Target) (domain.Version, error) {
	row, err := q.ExecutionDefinition(ctx, sqlc.ExecutionDefinitionParams{Tenant: t.Tenant, App: t.App, Actor: t.User, ActorRole: t.Role, Workflow: t.Workflow, Draft: t.Draft})
	if err != nil {
		return domain.Version{}, noRow(err, domain.ErrNoWorkflow)
	}
	return domain.Version{Tenant: row.Tenant, App: row.App, ID: row.ID, Mode: row.Mode, Type: row.Type, Version: row.Version, Kind: row.Kind,
		Graph: row.Graph, Environment: row.EnvironmentVariables, Features: row.Features, Conversation: row.ConversationVariables}, nil
}

// WithMessage binds the creation of an admitted chat turn to this copy
// only. A quota denial, stale publication, or duplicate task rolls it back.
func (s Runs) WithMessage(begin func(context.Context, *sqlc.Queries) error) Runs {
	s.beginMessage = begin
	return s
}

func (s Runs) Schedule(ctx context.Context, e domain.Execution, limit int) error {
	if s.Pool == nil || !e.Valid() {
		return domain.ErrRunConflict
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	o, v := e.Owner, e.Definition
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		conversation := o.Conversation
		if s.beginMessage != nil {
			if o.Mode != "advanced-chat" || e.Message == "" || conversation == "" {
				return domain.ErrRunConflict
			}
			// The callback inserts or revalidates the row under the app lock.
			conversation = ""
		}
		cap, err := q.LockExecutionApp(ctx, sqlc.LockExecutionAppParams{Tenant: o.Tenant, App: o.App, Conversation: conversation, ActorRole: o.Role, Actor: o.User})
		if err != nil {
			return noRow(err, domain.ErrNoWorkflow)
		}
		target := domain.Target{Principal: o.Principal(), Workflow: o.Workflow}
		if v.Version == "draft" {
			target.Workflow, target.Draft = "", true
		}
		current, err := definition(ctx, q, target)
		if err != nil {
			return err
		}
		if current != v {
			return domain.ErrRunConflict
		}
		appLimit := int(cap)
		if appLimit == 0 {
			appLimit = s.DefaultLimit
		}
		if appLimit > 0 && (limit <= 0 || appLimit < limit) {
			limit = appLimit
		}
		if limit > 0 {
			n, err := q.ActiveExecutions(ctx, sqlc.ActiveExecutionsParams{Tenant: o.Tenant, App: o.App})
			if err != nil {
				return err
			}
			if n >= int64(limit) {
				return domain.ErrActiveLimit
			}
		}
		var connectionContext *string
		if e.Connections != nil {
			if err := guestaccess.Lock(ctx, q, *e.Connections); err != nil {
				return err
			}
			data, err := json.Marshal(e.Connections)
			if err != nil {
				return err
			}
			encoded := string(data)
			connectionContext = &encoded
		}
		if s.beginMessage != nil {
			if err = s.beginMessage(ctx, q); err != nil {
				return err
			}
		}
		if e.Origin == "trigger" {
			if err = expectOne(q.LinkTriggerRun(ctx, sqlc.LinkTriggerRunParams{RunID: o.Run, TriggerReservation: e.TriggerReservation, LogID: e.TriggerLog, Tenant: o.Tenant, App: o.App, Workflow: o.Workflow, NodeID: e.Entry, Kind: "trigger-" + e.Trigger, Actor: o.User, ActorRole: o.Principal().StoredRole(), Task: e.Task})); err != nil {
				return err
			}
		}
		if err = expectOne(q.CreateScheduledRun(ctx, sqlc.CreateScheduledRunParams{ConnectionContext: connectionContext, RunID: o.Run, Tenant: o.Tenant, App: o.App, Actor: o.User, ActorRole: o.Principal().StoredRole(),
			Task: e.Task, Workflow: o.Workflow, Graph: v.Graph, PinnedVersion: v.Version, Env: v.Environment, Variables: v.Conversation, Features: v.Features, Origin: e.Trigger, Inputs: string(e.Inputs)})); err != nil {
			return err
		}
		return expectOne(q.ScheduleExecution(ctx, sqlc.ScheduleExecutionParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Task: e.Task, Payload: payload, Reserved: e.Reservation != ""}))
	})
}

// Claim reserves either a specific run for an API process or the next job for
// a worker. The stored run, not the app's current publication, owns the graph.
func (s Runs) Claim(ctx context.Context, id string, ttl time.Duration) (domain.Job, bool, error) {
	if s.Pool == nil || ttl < time.Millisecond || id != "" && uuid.Validate(id) != nil {
		return domain.Job{}, false, domain.ErrLease
	}
	var j domain.Job
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		lease := uuid.NewString()
		row, err := q.ClaimExecution(ctx, sqlc.ClaimExecutionParams{RunID: id, Lease: lease, TtlMs: ttl.Milliseconds()})
		if err != nil {
			return err
		}
		if json.Unmarshal(row.Payload, &j.Execution) != nil {
			return domain.ErrRunConflict
		}
		o := j.Owner
		if o.Tenant != row.Tenant || o.App != row.App || o.Run != row.ID || j.Task != row.Task {
			return domain.ErrRunConflict
		}
		bound, err := q.StartExecution(ctx, sqlc.StartExecutionParams{RunID: o.Run, Tenant: o.Tenant, App: o.App, Workflow: o.Workflow, PinnedVersion: j.Definition.Version, Task: j.Task, ActorRole: o.Role, Actor: o.User})
		if err != nil {
			return noRow(err, domain.ErrRunConflict)
		}
		if j.Origin == "trigger" {
			if err = q.ProjectTriggerRun(ctx, sqlc.ProjectTriggerRunParams{Tenant: o.Tenant, App: o.App, RunID: o.Run}); err != nil {
				return err
			}
		}
		j.Definition.Graph = bound.Graph
		if !j.Valid() {
			return domain.ErrRunConflict
		}
		j.Lease, j.Attempt, j.Stopping, j.Uncertain = lease, int(row.Attempt), bound.Stopping, row.EffectPending
		j.Checkpoint, j.PauseID, j.Admitted = row.Checkpoint, row.PauseID, row.Admitted
		if j.PauseID != "" {
			j.Prior = domain.Run{Steps: int(bound.TotalSteps), Tokens: int(bound.TotalTokens), Elapsed: bound.ElapsedTime, Exceptions: int(bound.ExceptionsCount), Error: bound.Failure}
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Job{}, false, nil
	}
	if err != nil {
		return domain.Job{}, false, err
	}
	return j, true, nil
}

func (s Runs) Renew(ctx context.Context, j domain.Job, ttl time.Duration) error {
	if ttl < time.Millisecond || uuid.Validate(j.Lease) != nil {
		return domain.ErrLease
	}
	o := j.Owner
	stop, err := sqlc.New(s.Pool).RenewExecution(ctx, sqlc.RenewExecutionParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Lease: j.Lease, TtlMs: ttl.Milliseconds()})
	if err != nil {
		return noRow(err, domain.ErrLease)
	}
	if stop {
		return domain.ErrStopped
	}
	return nil
}

func (s Runs) Get(ctx context.Context, p domain.Principal, id string) (domain.Run, error) {
	if s.Pool == nil || !p.Valid() || uuid.Validate(id) != nil {
		return domain.Run{}, domain.ErrNoRun
	}
	return getRun(ctx, sqlc.New(s.Pool), p, id)
}

func getRun(ctx context.Context, q *sqlc.Queries, p domain.Principal, id string) (domain.Run, error) {
	r, err := q.OwnedExecution(ctx, sqlc.OwnedExecutionParams{RunID: id, Tenant: p.Tenant, App: p.App, Actor: p.User, ActorRole: p.Role})
	if err != nil {
		return domain.Run{}, noRow(err, domain.ErrNoRun)
	}
	o := domain.RunOwner{Tenant: p.Tenant, App: p.App, User: p.User, Role: p.Role, Run: r.ID, Workflow: r.Workflow, Mode: r.Mode, Conversation: r.Conversation}
	out := domain.Run{Owner: o, Task: r.Task, Type: r.Type, Status: r.Status, Trigger: r.TriggeredFrom, Version: r.Version, Inputs: json.RawMessage(r.Inputs), Outputs: json.RawMessage(r.Outputs),
		Elapsed: r.ElapsedTime, Tokens: int(r.TotalTokens), Steps: int(r.Steps), Exceptions: int(r.Exceptions), Error: r.Failure, Stopping: r.Stopping, Created: r.CreatedAt.Time}
	if r.FinishedAt.Valid {
		out.Finished = &r.FinishedAt.Time
	}
	return out, nil
}

func (s Runs) Stop(ctx context.Context, p domain.Principal, task string) error {
	_, err := s.SignalStop(ctx, p, task)
	return err
}

// SignalStop returns a run id only if a suspended job needs a final worker
// pass. An active job's lease holder observes the durable cancellation flag.
func (s Runs) SignalStop(ctx context.Context, p domain.Principal, task string) (string, error) {
	return s.signalStop(ctx, p, task, "", false)
}

// SignalEditorStop requires the console app_test_and_run permission. The editor
// can stop a task inside that app without assuming the run creator's identity.
func (s Runs) SignalEditorStop(ctx context.Context, p domain.Principal, task string) (string, error) {
	if p.Role != "account" {
		return "", domain.ErrNoRun
	}
	return s.signalStop(ctx, p, task, "", true)
}

// SignalRunStop distinguishes an unknown run from an owned run without a
// stoppable task. The task row is rechecked under lock before any mutation.
func (s Runs) SignalRunStop(ctx context.Context, p domain.Principal, id string) (string, error) {
	r, err := s.Get(ctx, p, id)
	if err != nil {
		return "", err
	}
	if r.Terminal() || r.Finished != nil || r.Task == "" {
		return "", domain.ErrNotStoppable
	}
	return s.signalStop(ctx, p, r.Task, r.Owner.Run, false)
}

func (s Runs) signalStop(ctx context.Context, p domain.Principal, task, expected string, editor bool) (string, error) {
	if s.Pool == nil || !p.Valid() || uuid.Validate(task) != nil {
		return "", domain.ErrNoRun
	}
	var wake string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.LockOwnedTask(ctx, sqlc.LockOwnedTaskParams{AppEditor: editor, Tenant: p.Tenant, App: p.App, Task: task, Actor: p.User, ActorRole: p.Role})
		if expected != "" && (errors.Is(err, pgx.ErrNoRows) || err == nil && (row.ID != expected || row.State == "finished")) {
			return domain.ErrNotStoppable
		}
		if err != nil {
			return noRow(err, domain.ErrNoRun)
		}
		if row.State == "finished" {
			return nil
		}
		if err = expectOne(q.SignalExecutionStop(ctx, sqlc.SignalExecutionStopParams{RunID: row.ID, Tenant: p.Tenant, App: p.App})); err != nil {
			return err
		}
		if err = closeWorkflowCalls(ctx, q, p.Tenant, p.App, row.ID); err != nil {
			return err
		}
		if row.PauseID != "" {
			if err = q.ExpireRunForms(ctx, sqlc.ExpireRunFormsParams{RunID: row.ID, Tenant: p.Tenant, App: p.App}); err != nil {
				return err
			}
		}
		if row.State == "paused" {
			if err = expectOne(q.MarkPauseResumed(ctx, sqlc.MarkPauseResumedParams{RunID: row.ID, PauseID: row.PauseID})); err != nil {
				return err
			}
			wake = row.ID
			return q.WakeStoppedExecution(ctx, sqlc.WakeStoppedExecutionParams{RunID: row.ID, Tenant: p.Tenant, App: p.App})
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return wake, nil
}

// Scheduled resolves a lost commit acknowledgement and distinguishes an exact
// retry from another operation carrying the same billing idempotency key.
func (s Runs) Scheduled(ctx context.Context, e domain.Execution) (bool, error) {
	payload, err := json.Marshal(e)
	if err != nil {
		return false, err
	}
	row, err := sqlc.New(s.Pool).CheckScheduledExecution(ctx, sqlc.CheckScheduledExecutionParams{Tenant: e.Owner.Tenant, RunID: e.Owner.Run})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if row.Graph == nil || *row.Graph != e.Definition.Graph || !bytes.Equal(row.Payload, payload) {
		return true, domain.ErrRunConflict
	}
	return true, nil
}

func (s Runs) ConfirmCharge(ctx context.Context, e domain.Execution) error {
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return expectOne(sqlc.New(s.Pool).ConfirmWorkflowCharge(ctx, sqlc.ConfirmWorkflowChargeParams{
		Tenant: e.Owner.Tenant, App: e.Owner.App, Task: e.Task, RunID: e.Owner.Run, Payload: payload,
	}))
}

func (s Runs) CreateToolFile(ctx context.Context, j domain.Job, f knowledge.Upload) error {
	o := j.Owner
	if !o.Principal().Valid() || f.Tenant != o.Tenant || f.Actor != o.User || f.Conversation != o.Conversation || f.Size < 0 || f.Size > 1<<31-1 {
		return domain.ErrRunConflict
	}
	return leaseWrite(sqlc.New(s.Pool).InsertWorkflowToolFile(ctx, sqlc.InsertWorkflowToolFileParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Actor: o.User, Lease: j.Lease, Conversation: o.Conversation, FileID: f.ID, ObjectKey: f.Key, Media: f.Media, Name: f.Name, Size: int32(f.Size)}))
}

func (s Runs) DraftBuilder(ctx context.Context, p domain.Principal) (string, string, error) {
	if p.Role != "account" || !p.Valid() {
		return "", "", domain.ErrNoWorkflow
	}
	row, err := sqlc.New(s.Pool).DraftBuilder(ctx, sqlc.DraftBuilderParams{Tenant: p.Tenant, App: p.App, Actor: p.User})
	return row.Creator, row.Role, noRow(err, domain.ErrNoWorkflow)
}
