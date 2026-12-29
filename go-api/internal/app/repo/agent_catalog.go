package repo

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) AgentReferences(ctx context.Context, sc domain.Scope, f domain.Filter, ids []string) (map[string]domain.AgentReferences, error) {
	out := make(map[string]domain.AgentReferences, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := sqlc.New(s.Pool).RosterReferences(ctx, sqlc.RosterReferencesParams{Tenant: sc.Tenant, TargetIds: ids, Unrestricted: f.Unrestricted, Permitted: f.Permitted})
	if err != nil {
		return nil, err
	}
	for _, v := range rows {
		refs := domain.AgentReferences{Count: v.ReferenceCount, Tags: v.Tags}
		if err = json.Unmarshal(v.Calling, &refs.Calling); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(v.Published, &refs.Published); err != nil {
			return nil, err
		}
		out[v.Agent] = refs
	}
	return out, nil
}
func (s *Store) InviteAgents(ctx context.Context, sc domain.Scope, f domain.Filter) (domain.Page, error) {
	page := domain.Page{Page: f.Page, Limit: f.Limit}
	row, err := sqlc.New(s.Pool).InviteAgents(ctx, sqlc.InviteAgentsParams{Tenant: sc.Tenant, App: sc.App, Keyword: f.Search, Tags: f.Tags, Unrestricted: f.Unrestricted, Permitted: f.Permitted, PageLimit: int32(f.Limit), PageOffset: int64(f.Page-1) * int64(f.Limit)})
	if err != nil {
		return page, err
	}
	page.Total, page.HasMore = row.Total, int64(f.Page)*int64(f.Limit) < row.Total
	if err = json.Unmarshal(row.Items, &page.Data); err != nil {
		return page, err
	}
	ids := make([]string, len(page.Data))
	for i, doc := range page.Data {
		ids[i] = doc["id"].(string)
	}
	refs, err := s.AgentReferences(ctx, sc, f, ids)
	if err != nil {
		return page, err
	}
	for i, id := range ids {
		refs[id].Invite(page.Data[i])
	}
	return page, nil
}

type rosterItem struct {
	App, Agent, Backing, Role, Conversation string
	Published                               bool
}

func (s *Store) AgentApps(ctx context.Context, sc domain.Scope, f domain.Filter) (domain.AgentPage, error) {
	page := domain.AgentPage{Page: domain.Page{Page: f.Page, Limit: f.Limit, Data: []domain.View{}}}
	q := sqlc.New(s.Pool)
	result, err := q.AgentAppPage(ctx, sqlc.AgentAppPageParams{Tenant: sc.Tenant, Account: sc.Account, OnlyMine: f.OnlyMine, Unrestricted: f.Unrestricted, Permitted: f.Permitted, Creators: f.Creators, Tags: f.Tags, Search: f.Search, SortBy: f.Sort, Published: f.Published, PageLimit: int32(f.Limit), PageOffset: int64(f.Page-1) * int64(f.Limit)})
	if err != nil {
		return page, err
	}
	page.Total, page.HasMore = result.Total, int64(f.Page*f.Limit) < result.Total
	page.Counts.Published, page.Counts.Drafts = result.PublishedCount, result.DraftCount
	var entries []rosterItem
	if err = json.Unmarshal(result.Items, &entries); err != nil || len(entries) == 0 {
		return page, err
	}
	apps, agents := make([]string, len(entries)), make([]string, len(entries))
	for i, e := range entries {
		apps[i], agents[i] = e.App, e.Agent
	}
	rows, err := q.ReadApps(ctx, sqlc.ReadAppsParams{Tenant: sc.Tenant, Account: sc.Account, Mode: "agent", Unrestricted: true, SelectedApps: apps, PageLimit: int32(f.Limit)})
	if err != nil {
		return page, err
	}
	docs := make(map[string]domain.View, len(rows))
	for _, row := range rows {
		doc, err := view(row, false)
		if err != nil {
			return page, err
		}
		docs[row.ID] = doc
	}
	refs, err := s.AgentReferences(ctx, sc, f, agents)
	if err != nil {
		return page, err
	}
	for _, e := range entries {
		doc, ref := docs[e.App], refs[e.Agent]
		if doc == nil || ref.Tags == nil {
			continue
		}
		if e.Conversation == "" {
			sc.App, sc.Agent = e.Backing, e.Agent
			build, err := s.AgentBuild(ctx, sc)
			if err != nil {
				return page, err
			}
			e.Conversation = build.Conversation
		}
		delete(doc, "bound_agent_id")
		doc["id"], doc["app_id"], doc["backing_app_id"], doc["hidden_app_backed"] = e.Agent, e.App, e.Backing, false
		doc["role"], doc["debug_conversation_id"], doc["active_config_is_published"] = e.Role, e.Conversation, e.Published
		ref.Summary(doc)
		page.Data = append(page.Data, doc)
	}
	return page, nil
}
