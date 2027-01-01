package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// DebugStep is a synchronous standalone execution. Its running record is
// committed before an executor can create files or bind an Agent session.
// It neither occupies a worker lease nor creates a workflow run.
type DebugStep struct {
	Runs     Runs
	Node     string
	Nested   bool
	Started  domain.NodeRecord
	finished bool
}

func (d *DebugStep) Record(ctx context.Context, j domain.Job, c domain.Change) error {
	o, v := j.Owner, j.Definition
	if j.Origin != "debugger" || o.Role != "account" || !j.Valid() {
		return domain.ErrRunConflict
	}
	if n := c.Start; n != nil {
		if d.Started.ID != "" || n.Node != d.Node || n.ID != n.Execution || n.Workflow != v.ID || n.App != o.App {
			return domain.ErrRunConflict
		}
		err := expectOne(sqlc.New(d.Runs.Pool).BeginDebugStep(ctx, sqlc.BeginDebugStepParams{
			Tenant: o.Tenant, App: o.App, Workflow: v.ID, Actor: o.User, ID: n.ID, Node: n.Node, Title: n.Title, NodeType: n.Type, Created: timestamp(n.Created),
			Graph: v.Graph, Environment: v.Environment, Features: v.Features, Variables: v.Conversation}))
		if err == nil {
			d.Started = *n
		}
		return err
	}
	if n := c.Finish; n != nil {
		if n.ID != d.Started.ID || n.Node != d.Node || d.finished {
			return domain.ErrRunConflict
		}
		if d.Nested && n.Type != "assigner" {
			c.Draft = nil
		}
		return d.end(ctx, o, *n, c.Draft)
	}
	return nil
}

func (d *DebugStep) end(ctx context.Context, o domain.RunOwner, n domain.NodeRecord, values []domain.DraftValue) error {
	err := pgx.BeginFunc(ctx, d.Runs.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := expectOne(q.EndDebugStep(ctx, sqlc.EndDebugStepParams{
			ID: n.ID, Tenant: o.Tenant, App: o.App, Workflow: o.Workflow, Actor: o.User, Status: n.Status, Finished: timestamp(n.Finished), Failure: n.Error,
			Inputs: string(n.Inputs), Process: string(n.Process), Outputs: string(n.Outputs), Metadata: string(n.Metadata)})); err != nil {
			return err
		}
		if n.Type == "agent" || n.Type == "agent-v2" {
			if err := q.RetireRunAgentWorkspaces(ctx, sqlc.RetireRunAgentWorkspacesParams{Tenant: o.Tenant, App: o.App, OwnerID: n.ID}); err != nil {
				return err
			}
		}
		return saveDraftValues(ctx, q, o.Principal(), values)
	})
	if err == nil {
		d.finished = true
	}
	return err
}

// Interrupt closes an unfinished record even when the client disconnected.
func (d *DebugStep) Interrupt(ctx context.Context, o domain.RunOwner, reason string) error {
	if d.finished || d.Started.ID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	n := d.Started
	n.Status, n.Error, n.Finished = "failed", reason, time.Now().UTC()
	return d.end(ctx, o, n, nil)
}

func (d *DebugStep) CreateToolFile(ctx context.Context, j domain.Job, f knowledge.Upload) error {
	o := j.Owner
	if d.Started.ID == "" || j.Origin != "debugger" || o.Role != "account" || f.Tenant != o.Tenant || f.Actor != o.User || f.Size < 0 || f.Size > 1<<31-1 {
		return domain.ErrRunConflict
	}
	return expectOne(sqlc.New(d.Runs.Pool).InsertDebugToolFile(ctx, sqlc.InsertDebugToolFileParams{
		Tenant: o.Tenant, App: o.App, Workflow: o.Workflow, ID: d.Started.ID, Actor: o.User, FileID: f.ID, ObjectKey: f.Key, Media: f.Media, Name: f.Name, Size: int32(f.Size),
	}))
}

func (s Runs) FinishExternalDebug(ctx context.Context, p domain.Principal, anchor string, n domain.NodeRecord, values []domain.DraftValue) error {
	if p.Role != "account" || !p.Valid() || n.ID != n.Execution || n.App != p.App || anchor == "" {
		return domain.ErrRunConflict
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		latest, err := q.FinishExternalDebug(ctx, sqlc.FinishExternalDebugParams{
			ID: n.ID, Tenant: p.Tenant, App: p.App, Workflow: n.Workflow, Actor: p.User, Node: n.Node, Anchor: anchor, Status: n.Status,
			Finished: timestamp(n.Finished), Failure: n.Error, Inputs: string(n.Inputs), Outputs: string(n.Outputs), Metadata: string(n.Metadata)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || !latest {
			return err
		}
		return saveDraftValues(ctx, q, p, values)
	})
}
