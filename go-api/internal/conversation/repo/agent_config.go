package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// A pinned snapshot can remain active for earlier conversations after the
// author publishes a replacement. Resolve the requested version, never latest.
func (s Store) AgentConfig(ctx context.Context, t domain.AgentConfigTarget) (domain.AgentConfig, error) {
	a := domain.AgentConfig{AgentConfigTarget: t}
	if !t.Valid() {
		return a, domain.ErrInvalid
	}
	raw, err := sqlc.New(s.Pool).AgentConfigForRuntime(ctx, sqlc.AgentConfigForRuntimeParams{Agent: t.Agent, Tenant: t.Tenant, Snapshot: t.Version})
	if err != nil {
		return a, noRow(err, identity.Reject(404, "agent_not_found", "Agent not found."))
	}
	if raw == "" {
		return a, identity.Reject(404, "config_version_not_found", "Config version not found.")
	}
	a.Soul, err = run.ParseAgentSoul(raw)
	return a, err
}
