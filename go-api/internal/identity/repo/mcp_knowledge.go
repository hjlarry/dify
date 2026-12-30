package repo

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

var knowledgeResource = domain.MCPResource{Path: domain.KnowledgeResource}

func (s *Store) KnowledgeGrants(ctx context.Context, tenant, account string) ([]domain.KnowledgeGrant, error) {
	rows, err := sqlc.New(s.pool).ListKnowledgeGrants(ctx, sqlc.ListKnowledgeGrantsParams{Resources: knowledgeResource.Paths(), Tenant: tenant, Account: account})
	if err != nil {
		return nil, err
	}
	grants := make([]domain.KnowledgeGrant, 0, len(rows))
	for _, row := range rows {
		grant := domain.KnowledgeGrant{
			MCPConnection: domain.MCPConnection{ID: row.ID, Workspace: tenant, Name: row.Name, Scopes: strings.Fields(row.Scope), CreatedAt: row.CreatedAt.Time},
			Kind:          row.Kind, Account: row.AccountID, AccountName: row.AccountName, Email: row.Email, Hint: row.Hint, Client: row.ClientName, Controls: row.Controls,
		}
		if row.ExpiresAt.Valid {
			grant.ExpiresAt = &row.ExpiresAt.Time
		}
		if row.LastUsedAt.Valid {
			grant.LastUsedAt = &row.LastUsedAt.Time
		}
		grants = append(grants, grant)
	}
	return grants, nil
}

func knowledgeOwner(ctx context.Context, q *sqlc.Queries, tenant, id string) (domain.KnowledgeOwner, error) {
	row, err := q.KnowledgeGrantOwner(ctx, sqlc.KnowledgeGrantOwnerParams{Tenant: tenant, GrantID: id, Resources: knowledgeResource.Paths()})
	if err != nil {
		return domain.KnowledgeOwner{}, notFound(err, domain.ErrKnowledgeGrant)
	}
	return domain.KnowledgeOwner{Account: row.Account, Live: row.Live}, nil
}

func (s *Store) KnowledgeOwner(ctx context.Context, tenant, id string) (domain.KnowledgeOwner, error) {
	return knowledgeOwner(ctx, sqlc.New(s.pool), tenant, id)
}

func (s *Store) CreateKnowledgeToken(ctx context.Context, g domain.KnowledgeGrant, digest string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		account, err := q.LockMCPAuthorizingAccount(ctx, sqlc.LockMCPAuthorizingAccountParams{Account: g.Account, Tenant: g.Workspace})
		if err != nil {
			return notFound(err, domain.ErrKnowledgeToken)
		}
		if !account.Active {
			return domain.ErrKnowledgeToken
		}
		enabled, err := q.MCPKnowledgeSwitch(ctx, g.Workspace)
		if err != nil {
			return err
		}
		if !enabled {
			return domain.ErrKnowledgeAccessOff
		}
		grant := sqlc.CreateKnowledgeGrantParams{GrantID: g.ID, Account: g.Account, Tenant: g.Workspace, Resource: domain.KnowledgeResource, Name: g.Name, Hint: g.Hint}
		expiry := time.Date(2999, 12, 31, 0, 0, 0, 0, time.UTC)
		if g.ExpiresAt != nil {
			expiry = *g.ExpiresAt
			grant.ExpiresAt = mcpExpiry(expiry)
		}
		if err = q.CreateKnowledgeGrant(ctx, grant); err != nil {
			return err
		}
		row, err := q.LockMCPGrant(ctx, g.ID)
		if err != nil {
			return err
		}
		if err = addMCPBearer(ctx, q, row, knowledgeResource, domain.MCPSecrets{AccessDigest: digest, AccessExpiry: expiry}); err != nil {
			return err
		}
		return q.AddMCPKnowledgeSpaces(ctx, sqlc.AddMCPKnowledgeSpacesParams{Tenant: g.Workspace, GrantID: g.ID, ControlIds: g.Controls})
	})
}

func (s *Store) SetKnowledgeSelection(ctx context.Context, tenant, account, id string, controls []string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockMCPGrant(ctx, id); err != nil {
			return notFound(err, domain.ErrKnowledgeGrant)
		}
		owner, err := knowledgeOwner(ctx, q, tenant, id)
		if err != nil {
			return err
		}
		if err = owner.CanEdit(account); err != nil {
			return err
		}
		if err = q.ClearKnowledgeSelection(ctx, sqlc.ClearKnowledgeSelectionParams{Tenant: tenant, GrantID: id}); err != nil {
			return err
		}
		return q.AddMCPKnowledgeSpaces(ctx, sqlc.AddMCPKnowledgeSpacesParams{Tenant: tenant, GrantID: id, ControlIds: controls})
	})
}

func (s *Store) SetKnowledgeAgentAccess(ctx context.Context, tenant, account string, enabled bool) error {
	return sqlc.New(s.pool).SetKnowledgeAgentAccess(ctx, sqlc.SetKnowledgeAgentAccessParams{Account: account, Tenant: tenant, Enabled: enabled})
}
