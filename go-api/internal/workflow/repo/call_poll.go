package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func confirmQuestions(ctx context.Context, q *sqlc.Queries, p domain.CallParent, seen []domain.CallQuestion) error {
	if len(seen) == 0 {
		return nil
	}
	unique := make(map[domain.CallQuestion]bool, len(seen))
	for _, v := range seen {
		unique[v] = true
	}
	b, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	n, err := q.ConfirmAgentCallQuestions(ctx, sqlc.ConfirmAgentCallQuestionsParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID, Seen: b})
	if err != nil {
		return err
	}
	if n != int64(len(unique)) {
		return domain.ErrCallQuestion
	}
	return nil
}

func pendingQuestions(ctx context.Context, q *sqlc.Queries, p domain.CallParent, poll domain.CallPoll, inbox *domain.CallInbox) error {
	// Use Python's str.strip whitespace set independently of the DB locale.
	const spaces = " \t\n\v\f\r\x1c\x1d\x1e\x1f\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"
	args := sqlc.PendingAgentQuestionsParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID, Spaces: spaces, PageSize: 101}
	if poll.Finalize {
		args.PageSize = 1
	}
	if poll.AfterQuestion != "" {
		anchor, err := q.CallQuestionAnchor(ctx, sqlc.CallQuestionAnchorParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID, CursorID: poll.AfterQuestion})
		if err != nil {
			return noRow(err, domain.ErrDeliveryAnchor)
		}
		args.Anchor, args.Seq = anchor.CallID, anchor.Sequence
	}
	rows, err := q.PendingAgentQuestions(ctx, args)
	if err != nil {
		return err
	}
	if len(rows) > 100 {
		rows = rows[:100]
		inbox.NextQuestion = rows[99].MessageID
	}
	for _, r := range rows {
		if r.Expired {
			var obj map[string]json.RawMessage
			if json.Unmarshal(r.Payload, &obj) != nil || obj == nil {
				return domain.ErrCallJSON
			}
			obj["kind"] = json.RawMessage(`"input_expired"`)
			obj["reply_available"] = json.RawMessage("false")
			r.Payload, err = json.Marshal(obj)
			if err != nil {
				return err
			}
		}
		inbox.Results = append(inbox.Results, domain.CallUpdate{Kind: "actionable", ID: r.CallID, Sequence: r.Sequence, Payload: r.Payload})
	}
	return nil
}

func pendingOffers(ctx context.Context, q *sqlc.Queries, p domain.CallParent, after string, inbox *domain.CallInbox) error {
	args := sqlc.PendingAgentTerminalsParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID, Anchor: after}
	if after != "" {
		anchor, err := q.CallTerminalAnchor(ctx, sqlc.CallTerminalAnchorParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID, CursorID: after})
		if err != nil {
			return noRow(err, domain.ErrDeliveryAnchor)
		}
		args.AnchorTime = anchor
	}
	rows, err := q.PendingAgentTerminals(ctx, args)
	if err != nil {
		return err
	}
	updates, err := offerCalls(ctx, q, p, rows)
	if err != nil {
		return err
	}
	if len(updates) == 100 {
		inbox.NextCall = updates[99].ID
	}
	inbox.Results = append(inbox.Results, updates...)
	return nil
}

func incomingCall(ctx context.Context, q *sqlc.Queries, p domain.CallParent) (lockedCall, error) {
	row, err := q.NestedCallOwner(ctx, sqlc.NestedCallOwnerParams{Tenant: p.Tenant, Root: p.Root, ActorRole: p.StoredRole(), Actor: p.User, CallID: p.Call, Agent: p.Agent, ContextID: p.Conversation})
	if err != nil {
		return lockedCall{}, noRow(err, domain.ErrCallInactive)
	}
	owner, err := callParent(row)
	if err != nil {
		return lockedCall{}, err
	}
	return lockAgentCall(ctx, q, owner, p.Call)
}

func finalizeCalls(ctx context.Context, q *sqlc.Queries, p domain.CallParent, poll domain.CallPoll, questions bool, incoming lockedCall) (string, error) {
	gaps, err := q.ParentInputGaps(ctx, sqlc.ParentInputGapsParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID})
	if err != nil {
		return "", err
	}
	seen := make(map[domain.ResultReceipt]bool, len(poll.Receipts))
	for _, r := range poll.Receipts {
		seen[r] = true
	}
	review := questions
	for _, gap := range gaps {
		if gap.Settling {
			return "settling", nil
		}
		if gap.Token == "" || !seen[domain.ResultReceipt{ID: gap.CallID, Token: gap.Token}] {
			review = true
		}
	}
	if review {
		return "review", nil
	}
	if p.Call != "" {
		state, err := incoming.finalizeInput(ctx, q, poll.After)
		if err != nil || state != "sealed" {
			return state, err
		}
	}
	return "sealed", expectOne(q.SealAgentCallOutput(ctx, sqlc.SealAgentCallOutputParams{Tenant: p.Tenant, Launch: p.ID}))
}

// For a parent that is itself a child, lock the incoming call first. Commit
// its input seal together with the outgoing result check and output seal.
func (s Runs) PollCalls(ctx context.Context, p domain.CallParent, poll domain.CallPoll) (domain.CallInbox, error) {
	var inbox domain.CallInbox
	if err := poll.Validate(p); err != nil {
		return inbox, err
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		inbox.State = "closed"
		err := lockCallWorkflow(ctx, q, p)
		if errors.Is(err, domain.ErrCallInactive) {
			return nil
		}
		if err != nil {
			return err
		}
		var incoming lockedCall
		if poll.Finalize && p.Call != "" {
			incoming, err = incomingCall(ctx, q, p)
			if errors.Is(err, domain.ErrCallInactive) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		owner, err := lockCallOwner(ctx, q, p)
		if err != nil {
			return err
		}
		if owner.Sealed && poll.Finalize {
			inbox.State = "sealed"
			return nil
		}
		if owner.Closed || owner.Sealed || !owner.Deadline.After(time.Now()) {
			return nil
		}
		if err = confirmQuestions(ctx, q, p, poll.Seen); err != nil {
			return err
		}
		if poll.AfterCall == "" {
			if err = pendingQuestions(ctx, q, p, poll, &inbox); err != nil {
				return err
			}
		}
		if poll.Finalize {
			inbox.State, err = finalizeCalls(ctx, q, p, poll, len(inbox.Results) > 0, incoming)
			inbox.Results = nil
			return err
		}
		if poll.AfterQuestion == "" {
			if err = pendingOffers(ctx, q, p, poll.AfterCall, &inbox); err != nil {
				return err
			}
		}
		inbox.State = "ready"
		inbox.Active, err = q.HasLiveAgentCalls(ctx, sqlc.HasLiveAgentCallsParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID})
		return err
	})
	if err != nil {
		return domain.CallInbox{}, err
	}
	return inbox, nil
}
