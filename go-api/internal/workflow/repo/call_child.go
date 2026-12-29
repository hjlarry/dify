package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const (
	errRuntimeApp   domain.CallError = "native_runtime_app_unavailable"
	errChildApp     domain.CallError = "native_app_unavailable"
	errChildContext domain.CallError = "native_context_unavailable"
)

func (c lockedCall) liveChild(ctx context.Context, q *sqlc.Queries, create bool) (domain.CallRelease, error) {
	var empty domain.CallRelease
	w, err := c.work()
	if err != nil {
		return empty, err
	}
	if !w.SubmissionAllowed(time.Now()) || w.Record.Target.Kind != "dify" {
		return empty, domain.ErrCallInactive
	}
	g, err := q.LockChildAgent(ctx, sqlc.LockChildAgentParams{Tenant: c.parent.Tenant, Agent: w.Record.Target.ID})
	if err != nil {
		return empty, noRow(err, domain.ErrCallPin)
	}
	release, err := callRelease(ctx, q, c.parent, w.Record.Target, w.Record.Snapshot)
	if err != nil {
		return empty, err
	}
	if g.App == "" && create {
		if g.IconType == "image" && g.Icon != "" {
			if !domain.CallUUID(g.Icon) {
				return empty, errRuntimeApp
			}
			if _, err = q.AppIconOwned(ctx, sqlc.AppIconOwnedParams{Tenant: c.parent.Tenant, Icon: g.Icon}); err != nil {
				return empty, noRow(err, errRuntimeApp)
			}
		}
		release.App, err = q.CreateChildRuntimeApp(ctx, sqlc.CreateChildRuntimeAppParams{Tenant: c.parent.Tenant, Agent: release.Agent})
		if err != nil {
			return empty, noRow(err, errRuntimeApp)
		}
	} else {
		if g.App == "" || g.App != release.App {
			return empty, errChildApp
		}
		if _, err = q.LiveChildApp(ctx, sqlc.LiveChildAppParams{Tenant: c.parent.Tenant, App: g.App}); err != nil {
			return empty, noRow(err, errChildApp)
		}
	}
	return release, nil
}

// Give a published roster-only target an internal app before any remote
// allocation. Never repair a broken reference by replacing its identity.
func (s Runs) EnsureCallApp(ctx context.Context, d domain.CallPermit) (domain.CallRelease, error) {
	var release domain.CallRelease
	err := s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		var err error
		release, err = c.liveChild(ctx, q, true)
		return err
	})
	if err != nil {
		return domain.CallRelease{}, err
	}
	return release, nil
}

func childCaller(ctx context.Context, q *sqlc.Queries, d domain.CallPermit, scope domain.AgentScope, allocated bool) (sqlc.WorkflowAgentCallerRow, error) {
	var caller sqlc.WorkflowAgentCallerRow
	c, err := lockAgentCall(ctx, q, d.Parent, d.ID)
	if err != nil {
		return caller, err
	}
	if !c.row.DispatchToken.Valid || c.row.DispatchToken.String() != d.Token {
		return caller, domain.ErrCallDispatch
	}
	release, err := c.liveChild(ctx, q, false)
	if err != nil {
		return caller, err
	}
	w, err := c.work()
	if err != nil {
		return caller, err
	}
	if scope != w.ChildScope(release.App) {
		return caller, errChildContext
	}
	caller.AgentID, caller.SnapshotID = release.Agent, release.Snapshot
	o := scope.Owner
	conv, err := q.LockChildConversation(ctx, sqlc.LockChildConversationParams{App: o.App, Conversation: o.Conversation, ActorRole: o.Role, Actor: o.User})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if !allocated {
			return caller, nil
		}
		n, err := q.CreateChildConversation(ctx, sqlc.CreateChildConversationParams{App: o.App, Conversation: o.Conversation, ActorRole: o.Role, Actor: o.User, Title: domain.CallTaskTitle(w.Record.Input)})
		if err != nil {
			return caller, err
		}
		if n != 1 {
			return caller, errChildContext
		}
	case err != nil:
		return caller, err
	case allocated || !conv.Owned || conv.Participant == "":
		return caller, errChildContext
	default:
		caller.ParticipantID = conv.Participant
	}
	return caller, nil
}
