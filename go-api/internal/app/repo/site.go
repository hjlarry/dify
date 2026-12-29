package repo

import (
	"context"
	"encoding/json"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SharedSite(ctx context.Context, app identity.WebApp) (domain.Site, error) {
	var out domain.Site
	q := sqlc.New(s.Pool)
	r, err := q.SharedSite(ctx, sqlc.SharedSiteParams{Tenant: app.Tenant, App: app.App, Code: app.Code, Site: app.Site, ModelConfig: app.ModelConfig})
	if err != nil {
		return out, missing(err, identity.ErrWebMissing)
	}
	out.Plan, out.Mode = r.Plan, r.Mode
	if err = json.Unmarshal(r.Settings, &out.Settings); err != nil {
		return out, err
	}
	if r.CustomConfig != "" {
		if err = json.Unmarshal([]byte(r.CustomConfig), &out.Custom); err != nil {
			return out, err
		}
	}
	// 1.21.1 upgrades old chat rows on the first site read. A concurrent
	// publication must not inherit the mode of the previous model config.
	if r.Mode == "chat" && r.AgentMode != "" {
		var agent struct {
			Enabled  bool
			Strategy string
		}
		if err = json.Unmarshal([]byte(r.AgentMode), &agent); err != nil {
			return out, err
		}
		if agent.Enabled && (agent.Strategy == "react" || agent.Strategy == "function_call") {
			if _, err = q.UpgradeLegacyAgentMode(ctx, sqlc.UpgradeLegacyAgentModeParams{Tenant: app.Tenant, App: app.App, ModelConfig: app.ModelConfig}); err != nil {
				return out, err
			}
			out.Mode = "agent-chat"
		}
	}
	return out, nil
}
