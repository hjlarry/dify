package adapter

import (
	"context"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (c *Client) AgentStrategy(ctx context.Context, tenant string, id domain.ID, name string) (domain.AgentStrategy, error) {
	var out domain.AgentStrategy
	if name == "" || id.Check("") != nil {
		return out, domain.ErrInvalid
	}
	var row struct {
		Tenant      string `json:"tenant_id"`
		Provider    string
		Plugin      string `json:"plugin_id"`
		Identifier  string `json:"plugin_unique_identifier"`
		Meta        struct{ Version string }
		Declaration struct {
			Identity   struct{ Name, Icon string }
			Strategies []struct {
				Identity   struct{ Name string }
				Parameters []domain.StrategyParameter
			}
		}
	}
	err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/agent_strategy", query: url.Values{"provider": {id.Name}, "plugin_id": {id.Plugin}}}, &row)
	if err != nil {
		return out, err
	}
	actual, err := domain.ProviderID(row.Plugin, row.Provider)
	identity := row.Declaration.Identity
	if err != nil || actual != id || row.Tenant != tenant || row.Identifier == "" || id.Check(row.Identifier) != nil || identity.Name != id.Name && identity.Name != id.String() {
		return out, domain.ErrProtocol
	}
	for _, strategy := range row.Declaration.Strategies {
		if strategy.Identity.Name != name {
			continue
		}
		if out.Name != "" {
			return domain.AgentStrategy{}, domain.ErrProtocol
		}
		seen := map[string]bool{}
		for _, p := range strategy.Parameters {
			if seen[p.Name] || p.Name == "" || p.Type == "" {
				return domain.AgentStrategy{}, domain.ErrProtocol
			}
			seen[p.Name] = true
		}
		out = domain.AgentStrategy{Tenant: tenant, Identifier: row.Identifier, ID: id, Name: name, Parameters: strategy.Parameters, MetaVersion: row.Meta.Version, Icon: identity.Icon}
	}
	if out.Name == "" {
		return out, domain.ErrMissing
	}
	return out, nil
}

func (c *Client) InvokeAgent(ctx context.Context, r domain.AgentRequest, emit func(domain.ToolMessage) error) error {
	s := r.Strategy
	if s.Name == "" || s.Identifier == "" || r.User == "" || r.App == "" || emit == nil {
		return domain.ErrInvalid
	}
	d := domain.Dispatch{Tenant: s.Tenant, Identifier: s.Identifier, ID: s.ID}
	if r.ToolCredentials == nil {
		r.ToolCredentials = map[string]string{}
	}
	body := payload{User: r.User, App: r.App, Conversation: r.Conversation, Message: r.Message,
		Context: domain.Object{"credentials": domain.Object{"tool_credentials": r.ToolCredentials}},
		Data:    domain.Object{"agent_strategy_provider": s.ID.Name, "agent_strategy": s.Name, "agent_strategy_params": r.Parameters},
	}
	return c.messages(ctx, d, "agent_strategy/invoke", body, emit)
}
