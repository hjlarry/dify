package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) MCPKnowledgeSwitch(ctx context.Context, tenant string) (bool, error) {
	return sqlc.New(s.pool).MCPKnowledgeSwitch(ctx, tenant)
}

func (s *Store) MCPKnowledgeChoices(ctx context.Context, tenant, account string, ids []string) ([]domain.MCPKnowledgeChoice, error) {
	rows, err := sqlc.New(s.pool).MCPKnowledgeChoices(ctx, sqlc.MCPKnowledgeChoicesParams{Tenant: tenant, Account: account, ControlIds: ids, BlockedOnly: ids == nil})
	if err != nil {
		return nil, err
	}
	out := make([]domain.MCPKnowledgeChoice, len(rows))
	for i, r := range rows {
		out[i] = domain.MCPKnowledgeChoice{ID: r.ID, Enabled: r.Enabled}
	}
	return out, nil
}

func (s *Store) CountOtherMCPConnections(ctx context.Context, account, tenant, clientRef string, resources []string) (int, error) {
	n, err := sqlc.New(s.pool).CountOtherMCPConnections(ctx, sqlc.CountOtherMCPConnectionsParams{Account: account, Tenant: tenant, ClientRef: clientRef, Resources: resources})
	return int(n), err
}

func (s *Store) KnowledgeConnection(ctx context.Context, token, digest string) (domain.KnowledgeConnection, error) {
	row, err := sqlc.New(s.pool).KnowledgeConnection(ctx, sqlc.KnowledgeConnectionParams{Token: token, Digest: digest, Resource: domain.KnowledgeResource})
	if err != nil {
		return domain.KnowledgeConnection{}, notFound(err, domain.ErrKnowledgeToken)
	}
	return domain.KnowledgeConnection{Account: row.Account, Tenant: row.Tenant, Grant: row.GrantID, Client: row.ClientName, Kind: row.Kind, Controls: row.Controls, Enabled: row.Enabled}, nil
}
