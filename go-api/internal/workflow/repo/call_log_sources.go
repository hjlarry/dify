package repo

import (
	"cmp"
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type logSelection struct {
	root    string
	parents []string
	target  *domain.NativeLogTarget
}

func selectLog(ctx context.Context, q *sqlc.Queries, o domain.CallLogOrigin) (logSelection, error) {
	var sel logSelection
	if o.Agent != "" {
		if uuid.Validate(o.Agent) != nil {
			return sel, domain.ErrNoRun
		}
		if o.SourceCall != "" {
			if uuid.Validate(o.SourceCall) != nil {
				return sel, domain.ErrNoRun
			}
			row, err := q.NativeCallLogTarget(ctx, sqlc.NativeCallLogTargetParams{Tenant: o.Tenant, App: o.App, Agent: o.Agent, Source: o.SourceCall})
			if err != nil {
				return sel, err
			}
			a := domain.CallAssociation{ID: row.CallID, Context: row.Conversation, Root: row.Root, Parent: row.Parent, Execution: optionalValue(row.ExecutionRef)}
			execution, ok := a.VerifyLog(row.Metadata, row.SnapshotID)
			if !ok {
				return sel, domain.ErrNoRun
			}
			sel.root = row.Root
			sel.target = &domain.NativeLogTarget{Agent: o.Agent, Message: row.CallID, Conversation: row.Conversation, Execution: execution, Status: row.Status}
			if row.ChildExecution == execution {
				sel.parents = []string{row.CallID}
			}
			return sel, nil
		}
		if uuid.Validate(o.Message) != nil || uuid.Validate(o.Conversation) != nil {
			return sel, domain.ErrNoRun
		}
		sel.root = domain.AgentMessageLaunch(o.App, o.Message)
		id, err := q.MessageCallLogRoot(ctx, sqlc.MessageCallLogRootParams{Tenant: o.Tenant, App: o.App, Agent: o.Agent, Root: sel.root, Message: o.Message, Conversation: o.Conversation})
		if id != "" {
			sel.parents = []string{id}
		}
		return sel, err
	}
	return workflowLogSelection(ctx, q, o)
}

func workflowLogSelection(ctx context.Context, q *sqlc.Queries, o domain.CallLogOrigin) (logSelection, error) {
	var sel logSelection
	var graph string
	if o.Execution != "" && uuid.Validate(o.Execution) != nil {
		return sel, domain.ErrNoRun
	}
	param := sqlc.WorkflowLogParentsParams{Tenant: o.Tenant, App: o.App, Root: o.Run, Run: o.Run}
	if o.Node != "" {
		if o.Execution == "" {
			return sel, domain.ErrNoRun
		}
		row, err := q.DraftCallExecution(ctx, sqlc.DraftCallExecutionParams{Tenant: o.Tenant, App: o.App, Node: o.Node, Execution: o.Execution})
		if err != nil {
			return sel, err
		}
		param.Run, param.Root = row.RunID, cmp.Or(row.RunID, o.Execution)
		graph = optionalValue(row.GraphID)
	} else {
		if uuid.Validate(o.Run) != nil {
			return sel, domain.ErrNoRun
		}
		run, err := q.VisibleWorkflowCallRun(ctx, sqlc.VisibleWorkflowCallRunParams{Tenant: o.Tenant, App: o.App, Run: o.Run, Mode: o.Mode})
		if err != nil {
			return sel, err
		}
		param.Actor, param.ActorRole, param.Kind, param.Workflow = run.Actor, run.ActorRole, run.Kind, run.Workflow
		if o.Execution != "" {
			graph, err = q.PublishedCallExecution(ctx, sqlc.PublishedCallExecutionParams{Tenant: o.Tenant, App: o.App, Run: o.Run, Workflow: run.Workflow, Actor: run.Actor, ActorRole: run.ActorRole, Execution: o.Execution})
			if err != nil {
				return sel, err
			}
		} else {
			// Published downloads use the run address, with no node in the URL.
			param.WholeRun = true
		}
	}
	if !param.WholeRun {
		param.Attempts = []string{o.Execution}
		if id, err := uuid.Parse(graph); err == nil && id.String() != o.Execution {
			param.Attempts = append(param.Attempts, id.String())
		}
	}
	sel.root = param.Root
	parents, err := q.WorkflowLogParents(ctx, param)
	sel.parents = parents
	return sel, err
}

func (s logSelection) owner(ctx context.Context, q *sqlc.Queries, tenant, call string) (string, error) {
	if uuid.Validate(call) != nil || len(s.parents) == 0 {
		return "", domain.ErrNoRun
	}
	return q.DirectLogCallOwner(ctx, sqlc.DirectLogCallOwnerParams{Tenant: tenant, Root: s.root, Parents: s.parents, CallID: call})
}

func (s Runs) CallLogFile(ctx context.Context, o domain.CallLogOrigin, call, file string) (domain.LogDelivery, error) {
	var result domain.LogDelivery
	if uuid.Validate(file) != nil || uuid.Validate(call) != nil {
		return result, domain.ErrNoRun
	}
	err := s.callLogSnapshot(ctx, o.Principal, func(q *sqlc.Queries) error {
		sel, err := selectLog(ctx, q, o)
		if err != nil {
			return err
		}
		if o.SourceCall != "" && len(sel.parents) == 0 {
			return domain.ErrNoRun
		}
		parent, err := sel.owner(ctx, q, o.Tenant, call)
		if err != nil {
			if o.SourceCall != "" && errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrCallFileDenied
			}
			return err
		}
		rows, err := q.CallLogDeliveries(ctx, sqlc.CallLogDeliveriesParams{Tenant: o.Tenant, Account: o.User, Root: sel.root, Parent: parent, CallID: call, Files: []string{file}})
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return domain.ErrCallFileDenied
		}
		row := rows[0]
		result = domain.LogDelivery{Name: row.Name, Size: int64(row.Size), Key: row.ObjectKey}
		return nil
	})
	if errors.Is(err, domain.ErrNoRun) && o.Node == "" && o.SourceCall == "" {
		err = domain.ErrCallFileDenied
	}
	return result, err
}

func (s logSelection) validate(ctx context.Context, q *sqlc.Queries, o domain.CallLogOrigin) error {
	if len(s.parents) <= 1 {
		return nil
	}
	ok, err := q.ConsistentLogSource(ctx, sqlc.ConsistentLogSourceParams{Tenant: o.Tenant, App: o.App, Root: s.root, Parents: s.parents})
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrNoRun
	}
	return nil
}

func (s Runs) NativeLog(ctx context.Context, o domain.CallLogOrigin) (*domain.NativeLogTarget, error) {
	var target *domain.NativeLogTarget
	err := s.callLogSnapshot(ctx, o.Principal, func(q *sqlc.Queries) error {
		sel, err := selectLog(ctx, q, o)
		if err != nil {
			return err
		}
		target = sel.target
		if target == nil {
			return domain.ErrNoRun
		}
		target.Usage, err = callUsage(ctx, q, o.Tenant, target.Message, "dify", target.Execution)
		return err
	})
	return target, err
}
