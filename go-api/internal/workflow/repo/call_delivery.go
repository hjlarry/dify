package repo

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// The parent lock serializes terminal offers. A failed response reuses the
// same token, including when wait and pending race one another.
func offerCalls(ctx context.Context, q *sqlc.Queries, p domain.CallParent, rows []sqlc.AgentCall) ([]domain.CallUpdate, error) {
	updates := make([]domain.CallUpdate, len(rows))
	index := make(map[string]int, len(rows))
	var reserve, tail []string
	for i, r := range rows {
		if !r.TerminalAt.Valid || r.DeliveryConsumedAt.Valid || r.TerminalKey == nil {
			return nil, domain.CallError("terminal_identity_missing")
		}
		id := r.ID.String()
		switch r.Status {
		case "failed", "stopped":
			tail = append(tail, id)
		case "succeeded", "not_executed":
		default:
			return nil, domain.CallError("terminal_identity_missing")
		}
		index[id] = i
		updates[i] = domain.CallUpdate{Kind: "terminal", ID: id, Token: r.DeliveryToken.String(), Key: *r.TerminalKey, Status: r.Status, Reason: optionalValue(r.TerminalReason), Payload: r.OutputData}
		if !r.DeliveryToken.Valid {
			reserve = append(reserve, id)
		}
	}
	if len(reserve) > 0 {
		tokens, err := q.ReserveAgentCallResults(ctx, sqlc.ReserveAgentCallResultsParams{Tenant: p.Tenant, Launch: p.ID, Ids: reserve})
		if err != nil {
			return nil, err
		}
		if len(tokens) != len(reserve) {
			return nil, domain.ErrCallReceipt
		}
		for _, t := range tokens {
			updates[index[t.CallID]].Token = t.Token
		}
	}
	if len(tail) > 0 {
		partial, err := q.AgentCallProgressTail(ctx, sqlc.AgentCallProgressTailParams{Tenant: p.Tenant, Launch: p.ID, Ids: tail})
		if err != nil {
			return nil, err
		}
		for _, row := range partial {
			msg, err := callMessage(row)
			if err != nil {
				return nil, err
			}
			v := &updates[index[row.CallID.String()]]
			v.Partial = append(v.Partial, msg)
		}
	}
	if len(updates) > 0 {
		ids := make([]string, len(updates))
		for i, u := range updates {
			ids[i] = u.ID
		}
		files, err := deliveredFiles(ctx, q, p, ids)
		if err != nil {
			return nil, err
		}
		for i := range updates {
			updates[i].Files = files[updates[i].ID]
		}
	}
	return updates, nil
}

func (s Runs) WaitCall(ctx context.Context, p domain.CallParent, id string, after int32, seen []domain.CallQuestion) (domain.CallUpdate, error) {
	var v domain.CallUpdate
	if after < 0 {
		return v, domain.ErrCallCursor
	}
	if err := (domain.CallPoll{Seen: seen}).Validate(p); err != nil {
		return v, err
	}
	err := s.withCall(ctx, p, id, func(q *sqlc.Queries, c lockedCall) error {
		now := time.Now()
		r := c.row
		v = domain.CallUpdate{ID: id, Kind: "closed", Sequence: after}
		if !c.parentActive(now) {
			return nil
		}
		if r.TerminalAt.Valid {
			if r.DeliveryConsumedAt.Valid {
				v.Kind = "already_in_context"
				return nil
			}
			offers, err := offerCalls(ctx, q, p, []sqlc.AgentCall{r})
			if err != nil {
				return err
			}
			v = offers[0]
			return nil
		}
		if r.WaitEndedAt.Valid || !now.Before(c.deadline()) {
			v.Kind, v.Reason, v.Status = "ended", optionalValue(r.WaitEndedReason), r.Status
			if !r.WaitEndedAt.Valid {
				if err := expectOne(q.EndExpiredCallWait(ctx, sqlc.EndExpiredCallWaitParams{Tenant: p.Tenant, CallID: id})); err != nil {
					return err
				}
				v.Reason = "deadline_exceeded"
			}
			page, err := c.page(ctx, q, 0, false)
			if err != nil {
				return err
			}
			v.Partial = []domain.CallMessage{}
			for _, m := range page.Items {
				if m.Kind == "progress" {
					v.Partial = append(v.Partial, m)
				}
			}
			return nil
		}
		v.Kind = "pending"
		if r.InputClosedSequence != nil || !c.feedable(now) {
			return nil
		}
		page, err := c.page(ctx, q, after, false)
		if err != nil {
			return err
		}
		v.Sequence = page.Cursor
		need := len(seen) > 0
		for _, m := range page.Items {
			if m.Kind == "needs_input" {
				need = true
				break
			}
		}
		if !need {
			return nil
		}
		questions, err := q.AgentCallQuestions(ctx, sqlc.AgentCallQuestionsParams{Tenant: p.Tenant, CallID: id})
		if err != nil {
			return err
		}
		unanswered := map[int32]bool{}
		for _, question := range questions {
			if !question.Answered {
				unanswered[question.Sequence] = !question.Seen
			}
		}
		for _, m := range page.Items {
			if m.Kind != "needs_input" || !unanswered[m.Sequence] {
				continue
			}
			var question struct{ Question string }
			if json.Unmarshal(m.Payload, &question) == nil && strings.TrimSpace(question.Question) != "" {
				v.Kind, v.Sequence, v.Payload = "actionable", m.Sequence, m.Payload
				return nil
			}
		}
		if !page.More && !r.InputClosedAt.Valid {
			for _, key := range seen {
				if _, ok := unanswered[key.Sequence]; ok && key.ID == id && key.Sequence <= after {
					v.Kind = "already_in_context"
					break
				}
			}
		}
		return nil
	})
	if err != nil {
		return domain.CallUpdate{}, err
	}
	return v, nil
}

func (s Runs) AckCallSnapshot(ctx context.Context, p domain.CallParent, native string, snapshot map[string]any) error {
	receipts, err := p.SavedReceipts(native, snapshot)
	if err != nil || len(receipts) == 0 {
		return err
	}
	checkpoint := "native-session:" + native
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		owner, err := lockCallOwner(ctx, q, p)
		if err != nil {
			return err
		}
		for _, r := range receipts {
			v, err := q.LockResultReceipt(ctx, sqlc.LockResultReceiptParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID, CallID: r.ID, Token: r.Token})
			if err != nil {
				return noRow(err, domain.ErrCallReceipt)
			}
			if v.Consumed {
				if v.Checkpoint != checkpoint {
					return domain.ErrCallCheckpoint
				}
				continue
			}
			if owner.Closed || !owner.Deadline.After(time.Now()) {
				return domain.ErrCallInactive
			}
			if err = expectOne(q.AckAgentCallResult(ctx, sqlc.AckAgentCallResultParams{Tenant: p.Tenant, Launch: p.ID, CallID: r.ID, Token: r.Token, Checkpoint: checkpoint})); err != nil {
				return err
			}
		}
		return nil
	})
}
