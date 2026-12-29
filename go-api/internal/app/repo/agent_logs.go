package repo

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	workflow "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type logKey struct {
	id       string
	workflow bool
}

func agentLogIndex(ctx context.Context, q *sqlc.Queries, sc domain.Scope, f domain.LogSelection, detail string) (domain.Page, []sqlc.AgentLogIndexRow, error) {
	page := domain.Page{Page: f.Page, Limit: f.Limit, Data: []domain.View{}}
	params := sqlc.AgentLogIndexParams{
		App: sc.App, Tenant: sc.Tenant, Agent: sc.Agent, Detail: detail,
		Scopes: f.Scopes, Callers: f.Callers, Keyword: f.Keyword,
		StartAt: pgtype.Timestamp{Time: f.Dates.Start, Valid: !f.Dates.Start.IsZero()}, EndAt: pgtype.Timestamp{Time: f.Dates.End, Valid: !f.Dates.End.IsZero()},
		ByStatus: len(f.Statuses) > 0, Statuses: f.Statuses, Filtered: len(f.Users)+len(f.Accounts) > 0, Users: f.Users, Accounts: f.Accounts,
		Created: f.Created, Ascending: f.Ascending, SkipRows: int64(f.Page-1) * int64(f.Limit), PageSize: int32(f.Limit),
	}
	for _, s := range f.Scopes {
		if s == "workflow" || strings.HasPrefix(s, "workflow:") {
			params.Workflow = true
		} else {
			params.Web = true
		}
	}
	if !params.Workflow && !params.Web {
		return page, nil, nil
	}
	rows, err := q.AgentLogIndex(ctx, params)
	if err != nil || len(rows) == 0 {
		return page, nil, err
	}
	page.Total = rows[0].Total
	if rows[0].ID == "" {
		return page, nil, nil
	}
	page.HasMore = params.SkipRows+int64(len(rows)) < page.Total
	return page, rows, nil
}

func (s *Store) AgentLogs(ctx context.Context, sc domain.Scope, f domain.LogSelection) (domain.Page, error) {
	var out domain.Page
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		page, rows, err := agentLogIndex(ctx, q, sc, f, "")
		out = page
		if err != nil || len(rows) == 0 {
			return err
		}
		args := sqlc.AgentLogHeadersParams{Tenant: sc.Tenant, App: sc.App, Agent: sc.Agent}
		for _, r := range rows {
			if r.Workflow {
				args.Executions = append(args.Executions, r.ID)
			} else {
				args.Conversations = append(args.Conversations, r.ID)
			}
		}
		headers, err := q.AgentLogHeaders(ctx, args)
		if err != nil {
			return err
		}
		byKey := make(map[logKey]sqlc.AgentLogHeadersRow, len(headers))
		for _, h := range headers {
			byKey[logKey{h.ID, h.Workflow}] = h
		}
		pending := map[string]domain.View{}
		for _, r := range rows {
			h, ok := byKey[logKey{r.ID, r.Workflow}]
			if !ok {
				return domain.ErrAgentMissing
			}
			item := agentLogHeader(r, h, f.Visible)
			if r.Delegated && (h.Title == "Agent Call context" || utf8.RuneCountInString(h.Title) == 255) {
				if h.Title == "Agent Call context" {
					item["title"] = ""
				}
				pending[r.ID] = item
			}
			out.Data = append(out.Data, item)
		}
		if len(pending) == 0 {
			return nil
		}
		var ids []string
		for id := range pending {
			ids = append(ids, id)
		}
		titles, err := q.AgentLogTaskTitles(ctx, sqlc.AgentLogTaskTitlesParams{Tenant: sc.Tenant, App: sc.App, Agent: sc.Agent, Ids: ids})
		if err != nil {
			return err
		}
		for _, t := range titles {
			if title := workflow.CallTaskTitle(t.LogInput); title != "" {
				pending[t.ID]["title"] = title
			}
		}
		return nil
	})
	return out, err
}

func agentLogHeader(r sqlc.AgentLogIndexRow, h sqlc.AgentLogHeadersRow, visible map[string]domain.LogIdentity) domain.View {
	positive := func(count, total int64) any {
		if total == 0 {
			return nil
		}
		return float64(count) / float64(total)
	}
	display := domain.LogIdentity{ID: h.AppID, Name: h.Name, IconType: h.IconType, Icon: h.Icon, Background: h.IconBackground}
	var caller, user, account any
	if h.UserID != "" {
		user = h.UserID
	}
	if h.AccountID != "" {
		account = h.AccountID
	}
	if r.Delegated {
		if c, ok := visible[r.Caller]; ok {
			display = c
			caller = c.Name
		} else {
			display = domain.LogIdentity{Name: "—"}
		}
	}
	source := display.Source("webapp:"+h.AppID, "webapp", h.AppID)
	if r.Workflow {
		id := strings.Join([]string{"workflow", h.AppID, h.WorkflowID, h.Version, h.NodeID}, ":")
		source = display.Source(id, "workflow", h.AppID)
		source["workflow_id"], source["workflow_version"], source["node_id"] = h.WorkflowID, h.Version, h.NodeID
	}
	return domain.View{"id": r.ID, "conversation_id": r.ID, "message_count": r.MessageCount, "title": h.Title,
		"created_at": r.CreatedAt, "updated_at": r.UpdatedAt, "unread": h.Unread, "status": r.State, "source": source,
		"end_user_id": user, "account_id": account, "end_user_session_id": h.SessionID,
		"caller_agent_name": caller, "is_sub_agent": r.Delegated,
		"user_rate": positive(h.UserPositive, h.UserTotal), "operation_rate": positive(h.AdminPositive, h.AdminTotal)}
}
