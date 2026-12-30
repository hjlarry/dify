package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) LegacyPauseIDs(ctx context.Context, after string) ([]string, error) {
	return sqlc.New(s.Pool).LegacyPauseIDs(ctx, after)
}

func (s Runs) LegacyPause(ctx context.Context, id string) (domain.Run, domain.Pause, string, error) {
	var run domain.Run
	var pause domain.Pause
	if uuid.Validate(id) != nil {
		return run, pause, "", domain.ErrPause
	}
	r, err := sqlc.New(s.Pool).LegacyPauseRun(ctx, id)
	if err != nil {
		return run, pause, "", noRow(err, domain.ErrPause)
	}
	o := domain.RunOwner{Tenant: r.Tenant, App: r.App, Workflow: r.Workflow, Run: r.RunID, User: r.Actor, Role: r.ActorRole, Mode: r.Mode, Conversation: r.Conversation}
	run = domain.Run{Owner: o, Task: r.Task, Message: r.Message, Trigger: r.TriggeredFrom, Version: r.Version, Type: r.Type, Inputs: json.RawMessage(r.Inputs), Outputs: json.RawMessage(r.Outputs), Steps: int(r.Steps), Tokens: int(r.TotalTokens), Exceptions: int(r.Exceptions), Elapsed: r.ElapsedTime, Created: r.CreatedAt.Time, Status: "paused"}
	pause = domain.Pause{ID: r.PauseID, Workflow: r.Workflow, Run: r.RunID, Key: r.StateObjectKey}
	return run, pause, r.Graph, nil
}

func (s Runs) CheckPauseForms(ctx context.Context, row domain.Pause, forms []domain.PendingForm) error {
	return checkPauseForms(ctx, sqlc.New(s.Pool), row, forms)
}
func checkPauseForms(ctx context.Context, q *sqlc.Queries, row domain.Pause, forms []domain.PendingForm) error {
	reasons, err := q.LegacyPauseReasons(ctx, row.ID)
	if err != nil {
		return err
	}
	if len(reasons) != len(forms) || len(forms) == 0 {
		return domain.ErrPause
	}
	items := map[string]string{}
	for _, item := range forms {
		items[item.Record.ID] = item.Record.Node
	}
	for _, r := range reasons {
		if r.Type != "hitl_required" && r.Type != "human_input_required" || r.NodeID == "" || items[r.FormID] != r.NodeID {
			return domain.ErrPause
		}
		delete(items, r.FormID)
	}
	return nil
}

// Installation never runs a node, re-publishes a workflow, issues a second
// bill, or replaces an existing recipient. The Python-side object and pause
// remain readable until the run resumes. Concurrent installers cannot win
// the same task or overwrite a different pause.
func (s Runs) InstallLegacy(ctx context.Context, e domain.Execution, p domain.Suspension, events []domain.StreamEvent) error {
	o, v := e.Owner, e.Definition
	if !e.Valid() || !p.Pause.Valid(o) {
		return domain.ErrPause
	}
	guest, err := encodeGuestContext(e)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err = q.LockExecutionApp(ctx, sqlc.LockExecutionAppParams{Tenant: o.Tenant, App: o.App, Actor: o.User, ActorRole: o.Role, Conversation: o.Conversation}); err != nil {
			return noRow(err, domain.ErrNoWorkflow)
		}
		if err = expectOne(q.BindLegacyPause(ctx, sqlc.BindLegacyPauseParams{ConnectionContext: guest, Tenant: o.Tenant, App: o.App, Workflow: o.Workflow, RunID: o.Run, Task: e.Task, Actor: o.User, ActorRole: o.Role, Version: v.Version, Graph: v.Graph, PauseID: p.Pause.ID, ObjectKey: p.Pause.Key})); err != nil {
			return err
		}
		if err = checkPauseForms(ctx, q, p.Pause, p.Forms); err != nil {
			return err
		}
		if err = expectOne(q.InstallPausedExecution(ctx, sqlc.InstallPausedExecutionParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Task: e.Task, Payload: payload, PauseID: p.Pause.ID, Seq: int64(len(events))})); err != nil {
			return err
		}
		_, err = eventBatch(ctx, q, o, 0, events)
		return err
	})
}
