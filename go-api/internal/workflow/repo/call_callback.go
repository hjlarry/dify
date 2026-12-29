package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// ChildCallback resolves a trusted runtime callback against the current
// generation. Model requests omit both the call ID and the dispatch token.
func (s Runs) ChildCallback(ctx context.Context, tenant, app, conversation string, child domain.ChildIdentity) (domain.CallWork, string, error) {
	var empty domain.CallWork
	native, err := uuid.Parse(child.Run)
	if err != nil || !domain.CallUUID(tenant) || !domain.CallUUID(app) || !domain.CallUUID(conversation) {
		return empty, "", domain.ErrCallUnavailable
	}
	child.Run = native.String()
	q := sqlc.New(s.Pool)
	id, err := q.ActiveAgentChild(ctx, sqlc.ActiveAgentChildParams{Tenant: tenant, ContextID: conversation})
	if err != nil {
		return empty, "", noRow(err, domain.ErrCallUnavailable)
	}
	if child.ID != "" || child.Token != "" {
		if !child.Valid() || id != child.ID {
			return empty, "", domain.ErrCallUnavailable
		}
	}
	row, err := q.AgentWorkOwner(ctx, id)
	if err != nil {
		return empty, "", noRow(err, domain.ErrCallUnavailable)
	}
	p, err := callParent(row)
	if err != nil {
		return empty, "", err
	}
	var w domain.CallWork
	var participant string
	err = s.withCall(ctx, p, id, func(q *sqlc.Queries, c lockedCall) error {
		if !c.feedable(time.Now()) || c.row.Status != "running" || c.row.ContextID.String() != conversation || p.Tenant != tenant {
			return domain.ErrCallInactive
		}
		if child.ID == "" {
			child.ID, child.Token = id, c.row.DispatchToken.String()
		}
		if state, err := c.authorizeChild(child); err != nil || state != "" {
			return domain.ErrCallUnavailable
		}
		var err error
		w, err = c.work()
		if err != nil {
			return err
		}
		if w.Record.Target.Kind == "temporary" {
			if app != p.App {
				return domain.ErrCallUnavailable
			}
			return lockTemporarySource(ctx, q, p)
		}
		conv, err := q.LockChildConversation(ctx, sqlc.LockChildConversationParams{App: app, Conversation: conversation, ActorRole: p.Role, Actor: p.User})
		if err != nil {
			return noRow(err, errChildContext)
		}
		if !conv.Owned || conv.Participant == "" {
			return errChildContext
		}
		participant = conv.Participant
		return nil
	})
	if err != nil {
		return empty, "", err
	}
	return w, participant, nil
}

// KnowledgeChild maps a legacy app-only request to exactly one candidate.
// The caller must recheck the dispatch and grants before accessing data.
func (s Runs) KnowledgeChild(ctx context.Context, tenant, app, actor string) (string, string, error) {
	rows, err := sqlc.New(s.Pool).KnowledgeChildContext(ctx, sqlc.KnowledgeChildContextParams{Tenant: tenant, App: app, Actor: actor})
	if err != nil {
		return "", "", err
	}
	if len(rows) != 1 {
		return "", "", domain.ErrCallUnavailable
	}
	return rows[0].ContextID, rows[0].Native, nil
}
