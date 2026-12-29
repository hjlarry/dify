package repo

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	chat "github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) AgentLogMessages(ctx context.Context, sc domain.Scope, f domain.LogSelection, conversation string) (domain.Page, bool, error) {
	var out domain.Page
	mark := false
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		page, rows, err := agentLogIndex(ctx, q, sc, f, conversation)
		out = page
		if err != nil || len(rows) == 0 {
			return err
		}
		messages := map[logKey]domain.View{}
		var ids []string
		for _, r := range rows {
			if !r.Workflow {
				ids = append(ids, r.ID)
				continue
			}
			n, err := q.AgentLogExecution(ctx, sqlc.AgentLogExecutionParams{Tenant: sc.Tenant, Agent: sc.Agent, Execution: r.ID})
			if err != nil {
				return err
			}
			item := domain.WorkflowLogMessage(n.Title, n.Inputs, n.Outputs, n.Metadata, n.Latency)
			item["from_end_user_id"], item["from_account_id"] = nil, nil
			switch n.CreatedByRole {
			case "account":
				item["from_account_id"] = n.Actor
			case "end_user":
				item["from_end_user_id"] = n.Actor
			}
			item["status"], item["error"] = r.State, n.Error
			messages[logKey{r.ID, true}] = item
		}
		if len(ids) > 0 {
			mark, err = webLogMessages(ctx, q, sc.App, conversation, ids, messages)
			if err != nil {
				return err
			}
		}
		for _, r := range rows {
			item := messages[logKey{r.ID, r.Workflow}]
			if item == nil {
				return domain.ErrAgentMissing
			}
			item["id"], item["message_id"], item["conversation_id"] = r.ID, r.ID, conversation
			item["created_at"], item["updated_at"] = r.CreatedAt, r.UpdatedAt
			out.Data = append(out.Data, item)
		}
		return nil
	})
	return out, mark && err == nil, err
}

func webLogMessages(ctx context.Context, q *sqlc.Queries, app, conversation string, ids []string, out map[logKey]domain.View) (bool, error) {
	messages, err := q.AgentLogMessages(ctx, sqlc.AgentLogMessagesParams{App: app, Conversation: conversation, Ids: ids})
	if err != nil {
		return false, err
	}
	feedbacks, err := q.AgentLogFeedbacks(ctx, sqlc.AgentLogFeedbacksParams{App: app, Ids: ids})
	if err != nil {
		return false, err
	}
	thoughts, err := q.AgentLogThoughts(ctx, sqlc.AgentLogThoughtsParams{App: app, Conversation: conversation, Ids: ids})
	if err != nil {
		return false, err
	}
	rates, steps := map[string][]domain.View{}, map[string][]domain.View{}
	for _, f := range feedbacks {
		rates[f.ID] = append(rates[f.ID], domain.View{"rating": f.Rating, "content": f.Content, "from_source": f.FromSource})
	}
	for _, t := range thoughts {
		row := (chat.StoredThought{ID: t.ID, Message: t.MessageID, Chain: t.Chain, Position: t.Position, Created: t.CreatedAt.Time.Unix(), Thought: t.Thought, Answer: t.Answer, Tool: t.Tool, Input: t.ToolInput, Observation: t.Observation, Files: t.Files, Labels: t.ToolLabelsStr, Meta: t.ToolMetaStr}).Public()
		steps[t.MessageID] = append(steps[t.MessageID], row)
	}
	nullable := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	mark := false
	for _, m := range messages {
		status, failure := domain.AgentMessageOutcome(m.Status, m.Error, m.Metadata)
		out[logKey{m.ID, false}] = domain.View{
			"query": m.Query, "answer": m.Answer, "status": status, "error": failure,
			"from_end_user_id": nullable(m.EndID), "from_account_id": nullable(m.AccountID), "feedback_enabled": true,
			"feedbacks": append([]domain.View{}, rates[m.ID]...), "agent_thoughts": append([]domain.View{}, steps[m.ID]...),
			"message_tokens": m.MessageTokens, "answer_tokens": m.AnswerTokens, "total_tokens": int64(m.MessageTokens) + int64(m.AnswerTokens),
			"total_price": m.Price, "currency": m.Currency, "latency": m.Latency,
		}
		mark = mark || m.Origin != "debugger"
	}
	return mark, nil
}

func (s *Store) MarkAgentLogRead(ctx context.Context, sc domain.Scope, conversation string) error {
	_, err := sqlc.New(s.Pool).MarkAgentLogRead(ctx, sqlc.MarkAgentLogReadParams{Tenant: sc.Tenant, Agent: sc.Agent, App: sc.App, Conversation: conversation, Account: sc.Account})
	return missing(err, domain.ErrAgentMissing)
}
