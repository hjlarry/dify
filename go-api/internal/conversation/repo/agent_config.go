package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// A pinned snapshot can remain active for earlier conversations after the
// author publishes a replacement. Resolve the requested version, never latest.
func (s Store) AgentConfig(ctx context.Context, t domain.AgentConfigTarget) (domain.AgentConfig, error) {
	a := domain.AgentConfig{AgentConfigTarget: t}
	if err := t.Validate(); err != nil {
		return a, err
	}
	raw, err := sqlc.New(s.Pool).AgentConfigForRuntime(ctx, sqlc.AgentConfigForRuntimeParams{Agent: t.Agent, Tenant: t.Tenant, Version: t.Version, Kind: t.Kind, OwnerID: t.DraftOwner()})
	if err != nil {
		return a, noRow(err, domain.ErrConfigAgent)
	}
	if raw == "" {
		return a, domain.ErrConfigVersion
	}
	a.Soul, err = run.DecodeAgentConfig(raw)
	return a, err
}
