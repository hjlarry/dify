package repo

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Members(ctx context.Context, tenant, api string, q domain.MemberQuery) (domain.MemberList, error) {
	var out domain.MemberList
	data, err := sqlc.New(s.pool).WorkspaceMembers(ctx, sqlc.WorkspaceMembersParams{
		Tenant: tenant, Api: api, Operators: q.Operators, Keyword: q.Keyword, PageLimit: q.Limit, PageOffset: int64(q.Limit) * int64(q.Page-1),
	})
	if err != nil {
		return out, err
	}
	if err = json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	if q.Limit == 0 {
		out.Total, out.Pending = nil, nil
	}
	return out, nil
}

func (s *Store) NonmemberEmails(ctx context.Context, tenant string, accounts []string) (map[string]string, error) {
	rows, err := sqlc.New(s.pool).NonmemberEmails(ctx, sqlc.NonmemberEmailsParams{Tenant: tenant, Accounts: accounts})
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Email
	}
	return out, nil
}

func (s *Store) PolicyProfiles(ctx context.Context, tenant string, ids []string) (map[string]domain.Member, error) {
	rows, err := sqlc.New(s.pool).PolicyMemberProfiles(ctx, sqlc.PolicyMemberProfilesParams{Tenant: tenant, Accounts: ids})
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.Member, len(rows))
	for _, a := range rows {
		out[a.ID] = domain.Member{ID: a.ID, Name: a.Name, Email: a.Email, Avatar: &a.Avatar}
	}
	return out, nil
}

func (s *Store) PolicyMaintainer(ctx context.Context, tenant, kind, id string) (string, error) {
	return sqlc.New(s.pool).PolicyResourceMaintainer(ctx, sqlc.PolicyResourceMaintainerParams{Tenant: tenant, Kind: kind, Resource: id})
}
