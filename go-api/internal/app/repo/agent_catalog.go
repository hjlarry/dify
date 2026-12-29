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
