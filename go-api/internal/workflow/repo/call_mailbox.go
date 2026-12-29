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

func callMessage(m sqlc.AgentCallMessage) (domain.CallMessage, error) {
	v := domain.CallMessage{Sequence: m.Sequence, Kind: m.Kind, Payload: m.Payload, Question: optionalValue(m.QuestionSequence), Unavailable: m.Unavailable}
	if len(m.MaterialIds) > 0 && json.Unmarshal(m.MaterialIds, &v.Materials) != nil {
		return domain.CallMessage{}, domain.ErrCallJSON
	}
	return v, nil
}

func (c lockedCall) page(ctx context.Context, q *sqlc.Queries, after int32, supplements bool) (domain.CallPage, error) {
	var page domain.CallPage
	if after < 0 {
		return page, domain.ErrCallCursor
	}
	const limit = 100
	rows, err := q.AgentCallMessagePage(ctx, sqlc.AgentCallMessagePageParams{Tenant: c.parent.Tenant, CallID: c.row.ID.String(), Supplements: supplements, CursorSeq: after, PageSize: limit + 1})
	if err != nil {
		return page, err
	}
	page = domain.CallPage{Items: []domain.CallMessage{}, Cursor: after, More: len(rows) > limit}
	for _, r := range rows[:min(limit, len(rows))] {
		m, err := callMessage(r)
		if err != nil {
			return domain.CallPage{}, err
		}
		page.Items = append(page.Items, m)
		page.Cursor = m.Sequence
	}
	return page, nil
}

func (s Runs) QueryCall(ctx context.Context, p domain.CallParent, id string, after int32) (domain.CallRecord, domain.CallPage, error) {
	var v domain.CallRecord
	var page domain.CallPage
	err := s.withCall(ctx, p, id, func(q *sqlc.Queries, c lockedCall) error {
		var err error
		v, err = c.record()
		if err != nil {
			return err
		}
		files, err := deliveredFiles(ctx, q, p, []string{id})
		if err != nil {
			return err
		}
		v.Files = files[id]
		page, err = c.page(ctx, q, after, false)
		return err
	})
	return v, page, err
}

func (c lockedCall) sealInput(ctx context.Context, q *sqlc.Queries, question int32) error {
	return expectOne(q.SealAgentCallInput(ctx, sqlc.SealAgentCallInputParams{Tenant: c.parent.Tenant, CallID: c.row.ID.String(), Question: question}))
}

func (c lockedCall) replyTarget(ctx context.Context, q *sqlc.Queries, p domain.CallPost) (int32, error) {
	if p.Proactive {
		return 0, nil
	}
	rows, err := q.AgentCallQuestions(ctx, sqlc.AgentCallQuestionsParams{Tenant: c.parent.Tenant, CallID: c.row.ID.String(), Question: p.Question})
	if err != nil {
		return 0, err
	}
	var target int32
	for _, r := range rows {
		if r.Answered {
			continue
		}
		if target > 0 {
			return 0, domain.ErrCallSequence
		}
		target = r.Sequence
	}
	if target == 0 && (p.Unavailable || p.Question != 0) {
		return 0, domain.ErrCallQuestion
	}
	return target, nil
}

// Serialize sequence assignment and input closure on the same owning call.
// An exact replay remains readable after the dispatch has ended.
func (c lockedCall) appendPost(ctx context.Context, q *sqlc.Queries, p domain.CallPost, log json.RawMessage) (int32, error) {
	digest, fp, err := p.Fingerprint()
	if err != nil {
		return 0, err
	}
	id := c.row.ID.String()
	prev, err := q.AgentCallMessageByKey(ctx, sqlc.AgentCallMessageByKeyParams{Tenant: c.parent.Tenant, CallID: id, Digest: digest})
	if err == nil {
		if prev.MessageKey != p.Key || prev.Fingerprint != fp || prev.Unavailable != p.Unavailable ||
			p.Question != 0 && p.Question != optionalValue(prev.QuestionSequence) || p.Proactive && prev.QuestionSequence != nil {
			return 0, domain.ErrMessageChanged
		}
		return prev.Sequence, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	if p.Kind == "supplement" {
		now := time.Now()
		if !c.parentActive(now) {
			return 0, domain.ErrCallInactive
		}
		if !c.feedable(now) || c.row.InputClosedAt.Valid {
			return 0, domain.ErrCallClosed
		}
		p.Question, err = c.replyTarget(ctx, q, p)
		if err != nil {
			return 0, err
		}
		if p.Unavailable {
			if err = c.sealInput(ctx, q, p.Question); err != nil {
				return 0, err
			}
		}
	} else if !c.row.TerminalAt.Valid && !c.ownsContext() {
		return 0, domain.ErrCallClaim
	}
	payload, err := json.Marshal(p.Payload)
	if err != nil {
		return 0, domain.ErrCallJSON
	}
	if len(log) == 0 {
		log, err = json.Marshal(domain.CallLogValue(p.Payload))
		if err != nil {
			return 0, domain.ErrCallJSON
		}
	}
	var materials []byte
	if len(p.Materials) > 0 {
		materials, err = json.Marshal(p.Materials)
		if err != nil {
			return 0, domain.ErrCallJSON
		}
	}
	row, err := q.AppendAgentCallMessage(ctx, sqlc.AppendAgentCallMessageParams{Tenant: c.parent.Tenant, CallID: id, MessageKey: p.Key, Digest: digest, Fingerprint: fp,
		Kind: p.Kind, Payload: payload, LogPayload: log, MaterialIds: materials, Question: p.Question, Unavailable: p.Unavailable})
	return row.Sequence, err
}

func (s Runs) SupplementCall(ctx context.Context, p domain.CallParent, id string, post domain.CallPost) (int32, error) {
	if post.Kind != "supplement" {
		return 0, domain.ErrCallOperation
	}
	var seq int32
	err := s.withCall(ctx, p, id, func(q *sqlc.Queries, c lockedCall) error {
		var err error
		seq, err = c.appendPost(ctx, q, post, nil)
		return err
	})
	return seq, err
}

func (s Runs) dispatchOwner(ctx context.Context, id, token string) (domain.CallParent, error) {
	if !domain.CallUUID(id) || !domain.CallUUID(token) {
		return domain.CallParent{}, domain.ErrCallUnavailable
	}
	row, err := sqlc.New(s.Pool).AgentCallDispatchOwner(ctx, sqlc.AgentCallDispatchOwnerParams{CallID: id, Token: token})
	if err != nil {
		return domain.CallParent{}, noRow(err, domain.ErrCallUnavailable)
	}
	return callParent(row)
}

func (s Runs) ChildMailbox(ctx context.Context, r domain.ChildRequest) (domain.ChildMailbox, error) {
	p, err := s.dispatchOwner(ctx, r.ID, r.Token)
	if err != nil {
		return domain.ChildMailbox{}, err
	}
	v := domain.ChildMailbox{Parent: p}
	err = s.withCall(ctx, p, r.ID, func(q *sqlc.Queries, c lockedCall) error {
		state, err := c.authorizeChild(r.ChildIdentity)
		if err != nil || state != "" {
			v.State = state
			return err
		}
		v.State = "closed"
		if r.After < 0 {
			return domain.ErrCallCursor
		}
		if r.Action == "request_input" {
			if r.Post.Kind != "needs_input" {
				return domain.ErrCallOperation
			}
			v.Sequence, err = c.appendPost(ctx, q, r.Post, nil)
			if err != nil {
				return err
			}
			if c.feedable(time.Now()) && (c.row.InputClosedSequence == nil || *c.row.InputClosedSequence == v.Sequence) {
				v.State = "accepted"
				v.Format = optionalValue(c.row.OutputFormat)
			}
			return nil
		}
		if !c.feedable(time.Now()) || c.row.Status != "running" && c.row.Status != "outcome_unknown" {
			return nil
		}
		switch r.Action {
		case "try_finalize":
			v.State, err = c.finalizeInput(ctx, q, r.After)
			return err
		case "expire_input":
			if r.Question <= 0 || c.row.InputClosedSequence != nil && *c.row.InputClosedSequence != r.Question {
				return domain.ErrCallQuestion
			}
			rows, err := q.AgentCallQuestions(ctx, sqlc.AgentCallQuestionsParams{Tenant: p.Tenant, CallID: r.ID, Question: r.Question})
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				return domain.ErrCallQuestion
			}
			if !rows[0].Answered {
				v.State = "expired"
				return c.sealInput(ctx, q, r.Question)
			}
		case "read", "publish_artifact":
		default:
			return domain.ErrCallOperation
		}
		v.State = "ready"
		v.Page, err = c.page(ctx, q, r.After, true)
		return err
	})
	if err != nil {
		return domain.ChildMailbox{}, err
	}
	return v, nil
}

func (c lockedCall) finalizeInput(ctx context.Context, q *sqlc.Queries, after int32) (string, error) {
	if !c.feedable(time.Now()) || c.row.ExecutionRef == nil || c.row.InputClosedSequence != nil {
		return "closed", nil
	}
	last, err := q.LastAgentCallSupplement(ctx, sqlc.LastAgentCallSupplementParams{Tenant: c.parent.Tenant, CallID: c.row.ID.String()})
	if err != nil {
		return "", err
	}
	if after > last {
		return "", domain.ErrCallCursor
	}
	if after < last {
		return "review", nil
	}
	return "sealed", c.sealInput(ctx, q, 0)
}
