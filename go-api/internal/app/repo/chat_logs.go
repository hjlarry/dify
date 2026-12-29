package repo

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ChatLogs(ctx context.Context, sc domain.Scope, f domain.ChatLogFilter) (domain.Page, error) {
	page := domain.Page{Page: f.Page, Limit: f.Limit, Data: []domain.View{}}
	if !domain.ChatMode(f.Mode) {
		return page, domain.ErrConsoleApp
	}
	if f.Annotated {
		return page, nil
	}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		skip := int64(f.Page-1) * int64(f.Limit)
		index, err := q.ChatLogIndex(ctx, sqlc.ChatLogIndexParams{
			Tenant: sc.Tenant, App: sc.App, Mode: f.Mode, Keyword: f.Keyword,
			Created: f.Created, Ascending: f.Ascending, Accounts: f.Accounts, Users: f.Users, Filtered: len(f.Accounts)+len(f.Users) > 0,
			StartAt: pgtype.Timestamp{Time: f.Dates.Start, Valid: !f.Dates.Start.IsZero()}, EndAt: pgtype.Timestamp{Time: f.Dates.End, Valid: !f.Dates.End.IsZero()},
			SkipRows: skip, PageSize: int32(f.Limit),
		})
		if err != nil || len(index) == 0 {
			return err
		}
		page.Total = index[0].Total
		if index[0].ID == "" {
			return nil
		}
		ids := make([]string, len(index))
		for i, r := range index {
			ids[i] = r.ID
		}
		rows, err := q.ChatLogRows(ctx, sqlc.ChatLogRowsParams{Tenant: sc.Tenant, App: sc.App, Mode: f.Mode, Ids: ids})
		if err != nil {
			return err
		}
		byID := make(map[string]domain.View, len(rows))
		for _, r := range rows {
			byID[r.ID] = chatLogView(r, false)
		}
		for _, id := range ids {
			if byID[id] == nil {
				return domain.ErrChatLog
			}
			page.Data = append(page.Data, byID[id])
		}
		page.HasMore = skip+int64(len(rows)) < page.Total
		return nil
	})
	return page, err
}

func (s *Store) ChatLog(ctx context.Context, sc domain.Scope, mode, id string) (domain.View, error) {
	if !domain.ChatMode(mode) {
		return nil, domain.ErrConsoleApp
	}
	var out domain.View
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		rows, err := q.ChatLogRows(ctx, sqlc.ChatLogRowsParams{Tenant: sc.Tenant, App: sc.App, Mode: mode, Ids: []string{id}})
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return domain.ErrChatLog
		}
		out = chatLogView(rows[0], true)
		return q.MarkChatLogRead(ctx, sqlc.MarkChatLogReadParams{Tenant: sc.Tenant, App: sc.App, Mode: mode, Conversation: id, Viewer: sc.Account})
	})
	return out, err
}

func chatLogView(r sqlc.ChatLogRowsRow, detail bool) domain.View {
	var user, account, readAt any
	if r.FromEndUserID.Valid {
		user = r.FromEndUserID.String()
	}
	if r.FromAccountID.Valid {
		account = r.FromAccountID.String()
	}
	if r.ReadAt.Valid {
		readAt = r.ReadAt.Time.Unix()
	}
	data := domain.View{
		"id": r.ID, "status": r.Status, "from_source": r.FromSource, "from_end_user_id": user, "from_account_id": account,
		"created_at": r.CreatedAt.Time.Unix(), "updated_at": r.UpdatedAt.Time.Unix(), "annotated": false,
		"model_config": chatLogConfig(r, detail), "message_count": r.Messages,
		"user_feedback_stats":  domain.View{"like": r.Likes, "dislike": r.Dislikes},
		"admin_feedback_stats": domain.View{"like": r.AdminLikes, "dislike": r.AdminDislikes},
	}
	if detail {
		data["introduction"] = r.Introduction
		return data
	}
	data["name"], data["summary"], data["read_at"] = r.Name, r.Summary, readAt
	data["from_end_user_session_id"], data["from_account_name"] = r.SessionID, r.AccountName
	data["status_count"] = nil
	if r.Runs > 0 {
		data["status_count"] = domain.View{"success": r.Succeeded, "failed": r.Failed, "partial_success": r.Partial, "paused": r.Paused}
	}
	return data
}

// A Chatflow stores an override directly. Classic conversations reconstruct
// their model configuration from the historical revision or per-turn override.
// Only fields declared by the corresponding Console response are public.
func chatLogConfig(r sqlc.ChatLogRowsRow, detail bool) domain.View {
	var fields map[string]json.RawMessage
	if r.Overrides != "" && json.Unmarshal([]byte(r.Overrides), &fields) != nil {
		fields = nil
	}
	field := func(key string, stored *string, fallback any) any {
		switch {
		case r.Mode == "advanced-chat":
			return fields[key]
		case r.Overrides != "":
			if fields["model"] == nil {
				return nil
			}
			if raw := fields[key]; raw != nil && (fallback == nil || string(raw) != "null") {
				return raw
			}
		case !r.HasConfig:
			return nil
		case stored != nil:
			if fallback == nil {
				return *stored
			}
			if json.Valid([]byte(*stored)) {
				return json.RawMessage(*stored)
			}
		}
		return fallback
	}
	cfg := domain.View{"model": field("model", r.Model, domain.View{}), "pre_prompt": field("pre_prompt", r.PrePrompt, nil)}
	if detail {
		cfg["opening_statement"] = field("opening_statement", r.OpeningStatement, nil)
		cfg["suggested_questions"] = field("suggested_questions", r.SuggestedQuestions, []any{})
		cfg["user_input_form"] = field("user_input_form", r.UserInputForm, []any{})
		cfg["agent_mode"] = field("agent_mode", r.AgentMode, domain.View{"enabled": false, "strategy": nil, "tools": []any{}, "prompt": nil})
	}
	return cfg
}
