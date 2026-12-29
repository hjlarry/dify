package repo

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Serialize read-modify-write on Agent then draft, in the same order as
// checkout and publish. The runtime may only mutate its own Build draft.
func (s Store) EditAgentConfig(ctx context.Context, t domain.AgentConfigTarget, edit domain.AgentConfigEdit) (domain.AgentConfig, error) {
	a := domain.AgentConfig{AgentConfigTarget: t}
	if err := t.Validate(); err != nil {
		return a, err
	}
	if t.Kind != "build_draft" {
		if _, err := s.AgentConfig(ctx, t); err != nil {
			return a, err
		}
		return a, identity.Reject(403, "config_not_writable", "config push is only allowed for build drafts")
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockEditableAgent(ctx, sqlc.LockEditableAgentParams{Tenant: t.Tenant, Agent: t.Agent}); err != nil {
			return noRow(err, domain.ErrConfigAgent)
		}
		raw, err := q.LockAgentDraft(ctx, sqlc.LockAgentDraftParams{Tenant: t.Tenant, Agent: t.Agent, Version: t.Version, Kind: t.Kind, OwnerID: t.DraftOwner()})
		if err != nil {
			return noRow(err, domain.ErrConfigVersion)
		}
		updated, soul, err := edit.Apply(raw)
		if err != nil {
			return err
		}
		a.Soul = soul
		if raw == updated {
			return nil
		}
		n, err := q.SaveEditedAgentDraft(ctx, sqlc.SaveEditedAgentDraftParams{Tenant: t.Tenant, Agent: t.Agent, Version: t.Version, Config: updated})
		if err == nil && n != 1 {
			return domain.ErrConfigVersion
		}
		return err
	})
	return a, err
}
