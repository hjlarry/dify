package repo

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func agentCLIStatus(ctx context.Context, q *sqlc.Queries, sc domain.Scope) (domain.AgentPATStatus, error) {
	row, err := q.AgentCLIStatus(ctx, sqlc.AgentCLIStatusParams{Viewer: sc.Account, Tenant: sc.Tenant, Agent: sc.Agent})
	if err != nil {
		return domain.AgentPATStatus{}, missing(err, domain.ErrAgentMissing)
	}
	if row.TokenID == "" {
		return domain.AgentPATStatus{}, nil
	}
	status := domain.AgentPATStatus{Enabled: true, Health: row.Health, Owner: row.IsOwner}
	if row.LastUsedAt.Valid {
		at := row.LastUsedAt.Time.UTC()
		status.Used = &at
	}
	if row.IssuerName != "" {
		status.Issuer = &row.IssuerName
	}
	if row.Suffix != "" {
		status.LastFour = &row.Suffix
	}
	return status, nil
}

func (s *Store) AgentPAT(ctx context.Context, sc domain.Scope) (domain.AgentPATStatus, error) {
	return agentCLIStatus(ctx, sqlc.New(s.Pool), sc)
}

// A nil issuer disables the binding. Serialize rotation on the Agent so
// two editors cannot leave a second usable credential behind.
func (s *Store) RotateAgentPAT(ctx context.Context, sc domain.Scope, issue domain.IssueAgentPAT) (domain.AgentPATStatus, error) {
	var result domain.AgentPATStatus
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		agent, err := q.LockAgentCLI(ctx, sqlc.LockAgentCLIParams{Tenant: sc.Tenant, Agent: sc.Agent})
		if err != nil {
			return missing(err, domain.ErrAgentMissing)
		}
		if agent.Status != "active" {
			return domain.ErrArchivedPAT
		}
		update := sqlc.BindAgentCLIParams{Tenant: sc.Tenant, Agent: sc.Agent, Previous: agent.TokenID}
		if issue != nil {
			token, secret, err := issue(agent.Name)
			if err != nil {
				return err
			}
			if token.Scopes.WorkspaceMode != "none" || token.Scopes.ResourceMode != "none" || token.ID == "" || secret == "" {
				return domain.ErrForbidden
			}
			update.TokenID = token.ID
			update.Ciphertext, err = s.tenantEncrypt(ctx, q, sc.Tenant)(secret)
			if err != nil {
				return err
			}
			if err = requireAgentWrite(q.InsertPersonalToken(ctx, sqlc.InsertPersonalTokenParams{Token: token.ID, Account: sc.Account, DisplayName: token.Name,
				Digest: token.Digest, Suffix: token.LastFour, ResourceMode: token.Scopes.ResourceMode, WorkspaceMode: token.Scopes.WorkspaceMode, Fingerprint: token.Fingerprint})); err != nil {
				return err
			}
		}
		if err = requireAgentWrite(q.BindAgentCLI(ctx, update)); err != nil {
			return err
		}
		result, err = agentCLIStatus(ctx, q, sc)
		return err
	})
	return result, err
}
