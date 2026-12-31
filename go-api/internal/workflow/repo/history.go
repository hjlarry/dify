package repo

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func lockRun(ctx context.Context, q *sqlc.Queries, j domain.Job) (int64, bool, error) {
	o := j.Owner
	if uuid.Validate(j.Lease) != nil {
		return 0, false, domain.ErrLease
	}
	row, err := q.LockRunningExecution(ctx, sqlc.LockRunningExecutionParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Lease: j.Lease, Workflow: o.Workflow, Actor: o.User, ActorRole: o.Role})
	return row.EventSeq, row.Stopping, noRow(err, domain.ErrLease)
}
func eventBatch(ctx context.Context, q *sqlc.Queries, o domain.RunOwner, seq int64, events []domain.StreamEvent) (int64, error) {
	for _, event := range events {
		if event.Kind == "" || !json.Valid(event.Body) {
			return 0, domain.ErrRunConflict
		}
		seq++
		if err := q.RecordWorkflowEvent(ctx, sqlc.RecordWorkflowEventParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Seq: seq, Kind: event.Kind, Body: event.Body}); err != nil {
			return 0, err
		}
	}
	return seq, nil
}
func (s Runs) Events(ctx context.Context, p domain.Principal, id string, after int64, n int) ([]domain.StreamEvent, error) {
	if s.Pool == nil || !p.Valid() || uuid.Validate(id) != nil || after < 0 || n <= 0 {
		return nil, domain.ErrNoRun
	}
	rows, err := sqlc.New(s.Pool).ReadWorkflowEvents(ctx, sqlc.ReadWorkflowEventsParams{Tenant: p.Tenant, App: p.App, RunID: id, Actor: p.User, ActorRole: p.Role, AfterSeq: after, PageSize: int32(min(n, 100))})
	if err != nil {
		return nil, err
	}
	out := make([]domain.StreamEvent, len(rows))
	for i, r := range rows {
		out[i] = domain.StreamEvent{Sequence: r.Seq, Kind: r.Kind, Body: r.Body}
	}
	return out, nil
}

func (s Runs) Record(ctx context.Context, j domain.Job, c domain.Change) error {
	return s.RecordBatch(ctx, j, []domain.Change{c})
}

// A pure wave and its checkpoint become visible together. A worker which
// crashes mid-wave can replay it without creating duplicate events or rows.
func (s Runs) RecordBatch(ctx context.Context, j domain.Job, batch []domain.Change) error {
	o := j.Owner
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		seq, stop, err := lockRun(ctx, q, j)
		if err != nil {
			return err
		}
		if stop {
			return domain.ErrStopped
		}
		var progress []byte
		var effect bool
		for _, c := range batch {
			if len(progress) > 0 {
				return domain.ErrRunConflict
			}
			effect = effect || c.Effect
			progress = c.Progress
		}
		seq, err = recordChanges(ctx, q, j, seq, batch)
		if err != nil {
			return err
		}
		return leaseWrite(q.AdvanceWorkflowJob(ctx, sqlc.AdvanceWorkflowJobParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Lease: j.Lease, Seq: seq, Effect: effect, Saved: len(progress) > 0, Checkpoint: progress}))
	})
}

func recordChanges(ctx context.Context, q *sqlc.Queries, j domain.Job, seq int64, batch []domain.Change) (int64, error) {
	o := j.Owner
	var err error
	for _, c := range batch {
		if c.Initial && j.Origin != "debugger" && j.Origin != "trigger" {
			from := j.Origin
			if from == "explore" {
				from = "installed-app"
			}
			if err = q.RecordWorkflowAppLog(ctx, sqlc.RecordWorkflowAppLogParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Origin: from}); err != nil {
				return 0, err
			}
		}
		if c.Finish != nil {
			if err = endNode(ctx, q, j, *c.Finish); err != nil {
				return 0, err
			}
		}
		if len(c.Sources) > 0 {
			if err = saveSources(ctx, q, j, c.Sources); err != nil {
				return 0, err
			}
		}
		if c.Start != nil {
			if err = beginNode(ctx, q, j, *c.Start); err != nil {
				return 0, err
			}
		}
		if len(c.Draft) > 0 {
			if j.Origin != "debugger" {
				return 0, domain.ErrRunConflict
			}
			if err = saveDraftValues(ctx, q, o.Principal(), c.Draft); err != nil {
				return 0, err
			}
		}
		for _, v := range c.Variables {
			if o.Conversation == "" || !json.Valid(v.Data) || uuid.Validate(v.ID) != nil {
				return 0, domain.ErrRunConflict
			}
			if err = expectOne(q.SaveConversationValue(ctx, sqlc.SaveConversationValueParams{Tenant: o.Tenant, App: o.App, Actor: o.User, ActorRole: o.Role, Conversation: o.Conversation, Variable: v.ID, Data: string(v.Data)})); err != nil {
				return 0, err
			}
		}
		seq, err = eventBatch(ctx, q, o, seq, c.Events)
		if err != nil {
			return 0, err
		}
	}
	return seq, nil
}

func leaseWrite(n int64, err error) error {
	if err == nil && n != 1 {
		return domain.ErrLease
	}
	return err
}

func timestamp(t time.Time) pgtype.Timestamp {
	return pgtype.Timestamp{Time: t.UTC(), Valid: !t.IsZero()}
}
func beginNode(ctx context.Context, q *sqlc.Queries, j domain.Job, n domain.NodeRecord) error {
	o := j.Owner
	if n.ID == "" || n.Execution == "" || n.Node == "" || n.Type == "" || n.Index < 1 || n.Index > math.MaxInt32 || n.Created.IsZero() {
		return domain.ErrRunConflict
	}
	if n.App != o.App || n.Workflow != o.Workflow {
		permitted := false
		for _, src := range j.Tools {
			if src.Workflow == n.Workflow && src.App == n.App {
				permitted = true
				break
			}
		}
		if !permitted {
			return domain.ErrRunConflict
		}
	}
	return expectOne(q.BeginNodeExecution(ctx, sqlc.BeginNodeExecutionParams{Tenant: o.Tenant, App: o.App, RunID: o.Run,
		NodeApp: n.App, NodeWorkflow: n.Workflow, ID: n.ID, Execution: n.Execution, Triggered: cmp.Or(n.Trigger, "workflow-run"), Ordinal: int32(n.Index), Predecessor: n.Previous,
		Node: n.Node, NodeType: n.Type, Title: n.Title, Created: timestamp(n.Created), ParentWorkflow: n.ParentWorkflow, ParentExecution: n.ParentExecution}))
}
func endNode(ctx context.Context, q *sqlc.Queries, j domain.Job, n domain.NodeRecord) error {
	if n.Finished.IsZero() {
		return domain.ErrRunConflict
	}
	switch n.Status {
	case "succeeded", "exception", "failed", "stopped", "paused", "retry":
	default:
		return domain.ErrRunConflict
	}
	return expectOne(q.FinishNodeExecution(ctx, sqlc.FinishNodeExecutionParams{Tenant: j.Owner.Tenant, App: n.App, Workflow: n.Workflow, RunID: j.Owner.Run,
		Execution: n.Execution, Node: n.Node, Inputs: string(n.Inputs), Outputs: string(n.Outputs), Process: string(n.Process), Metadata: string(n.Metadata), Status: n.Status, Failure: n.Error, Finished: timestamp(n.Finished)}))
}

// Finish serializes against Stop and any competing worker. A stop that
// acquired the run first forces the writer to publish a stopped outcome.
func (s Runs) Finish(ctx context.Context, j domain.Job, end domain.Completion) error {
	r := end.Run
	if r.Owner != j.Owner || r.Task != j.Task || r.Finished == nil || r.Finished.IsZero() || !r.Terminal() {
		return domain.ErrRunConflict
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		seq, stop, err := lockRun(ctx, q, j)
		if err != nil {
			return err
		}
		if stop && r.Status != "stopped" {
			return domain.ErrStopped
		}
		seq, err = recordChanges(ctx, q, j, seq, end.Changes)
		if err != nil {
			return err
		}
		o := j.Owner
		status := "stopped"
		if r.Status == "failed" {
			status = "failed"
		}
		if err = q.EndActiveNodes(ctx, sqlc.EndActiveNodesParams{Tenant: o.Tenant, RunID: o.Run, Status: status, Finished: timestamp(*r.Finished), Failure: r.Error}); err != nil {
			return err
		}
		if j.PauseID != "" {
			if err = q.ExpireRunForms(ctx, sqlc.ExpireRunFormsParams{RunID: o.Run, Tenant: o.Tenant, App: o.App}); err != nil {
				return err
			}
		}
		return endExecution(ctx, q, j, end, seq, "")
	})
}

func endExecution(ctx context.Context, q *sqlc.Queries, j domain.Job, end domain.Completion, seq int64, pause string) error {
	o, r := j.Owner, end.Run
	if min(r.Tokens, r.Steps, r.Exceptions) < 0 || max(r.Tokens, r.Steps, r.Exceptions) > math.MaxInt32 || r.Elapsed < 0 || math.IsNaN(r.Elapsed) || math.IsInf(r.Elapsed, 0) || len(r.Outputs) > 0 && !json.Valid(r.Outputs) {
		return domain.ErrRunConflict
	}
	state := "finished"
	var finished pgtype.Timestamp
	if pause != "" {
		state = "paused"
	} else {
		finished = timestamp(*r.Finished)
	}
	if err := expectOne(q.EndExecution(ctx, sqlc.EndExecutionParams{RunID: o.Run, Tenant: o.Tenant, App: o.App, Status: r.Status, Outputs: string(r.Outputs), Failure: r.Error,
		Elapsed: r.Elapsed, Tokens: int32(r.Tokens), Steps: int32(r.Steps), Exceptions: int32(r.Exceptions), Finished: finished})); err != nil {
		return err
	}
	if j.Origin == "trigger" {
		if err := q.ProjectTriggerRun(ctx, sqlc.ProjectTriggerRunParams{Tenant: o.Tenant, App: o.App, RunID: o.Run}); err != nil {
			return err
		}
	}
	if pause == "" {
		if err := closeWorkflowCalls(ctx, q, o.Tenant, o.App, o.Run); err != nil {
			return err
		}
		if err := q.RetireRunAgentWorkspaces(ctx, sqlc.RetireRunAgentWorkspacesParams{Tenant: o.Tenant, App: o.App, OwnerID: o.Run}); err != nil {
			return err
		}
	}
	if j.Message != "" && o.Mode == "advanced-chat" {
		if err := finishChatflow(ctx, q, j, end); err != nil {
			return err
		}
	}
	seq, err := eventBatch(ctx, q, o, seq, end.Events)
	if err != nil {
		return err
	}
	return leaseWrite(q.CloseExecutionJob(ctx, sqlc.CloseExecutionJobParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Lease: j.Lease, Seq: seq, State: state, PauseID: pause}))
}

func (s Runs) Position(ctx context.Context, j domain.Job) (domain.Position, error) {
	o := j.Owner
	var pos domain.Position
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, _, err := lockRun(ctx, q, j); err != nil {
			return err
		}
		r, err := q.ExecutionPosition(ctx, sqlc.ExecutionPositionParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, Actor: o.User, ActorRole: o.Role})
		if err != nil {
			return noRow(err, domain.ErrNoRun)
		}
		pos.Created, pos.Creator, pos.Index = r.CreatedAt.Time, r.Creator, int(r.Ordinal)
		if o.Mode == "advanced-chat" && j.Message != "" && (j.PauseID != "" || len(j.Checkpoint) > 0) {
			m, err := currentChat(ctx, q, o.Principal(), o.Run, true)
			if err != nil {
				return err
			}
			pos.Answer = m.Answer
		}
		rows, err := q.OpenNodeExecutions(ctx, sqlc.OpenNodeExecutionsParams{Tenant: o.Tenant, App: o.App, RunID: o.Run})
		if err != nil {
			return err
		}
		for _, v := range rows {
			pos.Open = append(pos.Open, domain.NodeRecord{ID: v.ID, Execution: v.Execution, Node: v.NodeID, Title: v.Title, Type: v.NodeType, Previous: v.Previous, Status: v.Status, Workflow: v.Workflow, App: v.NodeApp, Trigger: v.TriggeredFrom, Index: int(v.Index), Created: v.CreatedAt.Time})
		}
		return nil
	})
	return pos, err
}
