package repo

import (
	"context"
	"errors"
	"net/url"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func linkOwner(ctx context.Context, q *sqlc.Queries, arg sqlc.LogLinkOwnerParams) (*domain.CallLinkOwner, error) {
	row, err := q.LogLinkOwner(ctx, arg)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &domain.CallLinkOwner{Parent: row.Parent, Agent: row.Agent, App: row.App, Surface: row.Surface, Call: arg.Linked,
		Conversation: row.ConversationID.String(), Message: row.SourceMessageID.String(), Run: row.WorkflowRunID.String(),
		Attempt: row.ParentNodeExecutionID.String(), SourceCall: row.ParentCallID.String(), SameParent: arg.CurrentParent == row.Parent}, nil
}

func callTrace(ctx context.Context, q *sqlc.Queries, tenant, parent, call string) (*domain.CallTraceLink, error) {
	rows, err := q.CallTraceLink(ctx, sqlc.CallTraceLinkParams{Tenant: tenant, Parent: parent, CallID: call})
	if err != nil {
		return nil, err
	}
	for _, v := range rows {
		if v.SourceKind == "message" && v.Agent == "" {
			continue
		}
		run, err := uuid.Parse(v.Trace)
		if err != nil || uuid.NewSHA1(run, []byte("agent-call:"+call)).String() != v.Invocation {
			continue
		}
		u, err := url.Parse(v.SpanUrl)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			continue
		}
		return &domain.CallTraceLink{App: v.App, Agent: v.Agent, URL: v.SpanUrl, Span: v.SpanID}, nil
	}
	return nil, nil
}

// Open a proposed link through the same read path as the destination.
func (s Runs) ResolveLogLink(ctx context.Context, o domain.CallLogOrigin, owner domain.CallLinkOwner, caller bool) (*domain.CallLogLocation, error) {
	var location *domain.CallLogLocation
	err := s.callLogSnapshot(ctx, o.Principal, func(q *sqlc.Queries) error {
		var node string
		if caller && owner.Surface == "workflow" {
			if owner.Run == "" || owner.Attempt == "" {
				return domain.ErrNoRun
			}
			run, err := q.VisibleWorkflowCallRun(ctx, sqlc.VisibleWorkflowCallRunParams{Tenant: o.Tenant, App: o.App, Run: owner.Run, Mode: o.Mode})
			if err != nil {
				return err
			}
			rows, err := q.LogCallerNode(ctx, sqlc.LogCallerNodeParams{Tenant: o.Tenant, App: o.App, Run: owner.Run, Actor: run.Actor, ActorRole: run.ActorRole, Attempt: owner.Attempt, Agent: owner.Agent})
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				return domain.ErrNoRun
			}
			node = rows[0].NodeID
			o.Run, o.Execution = owner.Run, rows[0].Execution
		}
		sel, err := selectLog(ctx, q, o)
		if err != nil {
			return err
		}
		parent, err := sel.owner(ctx, q, o.Tenant, owner.Call)
		if err != nil {
			return err
		}
		if parent != owner.Parent {
			return domain.ErrNoRun
		}
		location = o.Location(owner.Call)
		if node != "" {
			location.Node = &node
		}
		if caller && sel.target != nil {
			location.Message = &sel.target.Message
			location.Conversation = &sel.target.Conversation
		}
		return nil
	})
	return location, err
}
