package usecase

import (
	"context"
	"log/slog"
	"slices"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type MCPKnowledgeConsent struct {
	Enabled bool     `json:"agent_access_enabled"`
	Blocked []string `json:"blocked_knowledge_base_ids"`
}

// A nil selection requests just the blocked choices for the consent page.
// In both directions local visibility and Enterprise read access must hold.
func (c *Console) readableMCPKnowledge(ctx context.Context, tenant, account string, ids []string) (map[string]bool, error) {
	choices, err := c.Accounts.MCPKnowledgeChoices(ctx, tenant, account, ids)
	if err != nil {
		return nil, err
	}
	access := make(map[string]bool, len(choices))
	var readable map[string]bool
	if c.Config.RBACEnabled && len(choices) > 0 {
		controls := make([]string, len(choices))
		for i, choice := range choices {
			controls[i] = choice.ID
		}
		readable, err = c.Enterprise.KnowledgeSpaceBatch(ctx, tenant, account, controls, false)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			slog.WarnContext(ctx, "knowledge space permissions unavailable during MCP authorization", "tenant", tenant)
			return access, nil
		}
	}
	for _, choice := range choices {
		if !c.Config.RBACEnabled || readable[choice.ID] {
			access[choice.ID] = choice.Enabled
		}
	}
	return access, nil
}

func (c *Console) DescribeMCPKnowledge(ctx context.Context, tenant, account string) (MCPKnowledgeConsent, error) {
	enabled, err := c.Accounts.MCPKnowledgeSwitch(ctx, tenant)
	if err != nil {
		return MCPKnowledgeConsent{}, err
	}
	choices, err := c.readableMCPKnowledge(ctx, tenant, account, nil)
	if err != nil {
		return MCPKnowledgeConsent{}, err
	}
	blocked := make([]string, 0, len(choices))
	for id := range choices {
		blocked = append(blocked, id)
	}
	slices.Sort(blocked)
	return MCPKnowledgeConsent{Enabled: enabled, Blocked: blocked}, nil
}

func (c *Console) CheckMCPKnowledge(ctx context.Context, tenant, account string, selected []string) ([]string, error) {
	enabled, err := c.Accounts.MCPKnowledgeSwitch(ctx, tenant)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, domain.Reject(403, "agent_access_disabled", "Agent access is turned off for this workspace")
	}
	if len(selected) == 0 || len(selected) > 100 {
		return nil, domain.Reject(422, "invalid_knowledge_bases", "Choose between 1 and 100 knowledge bases")
	}
	ids := make([]string, 0, len(selected))
	seen := map[string]bool{}
	for _, id := range selected {
		if id == "" {
			return nil, domain.Reject(422, "invalid_knowledge_bases", "Knowledge base ids must be strings")
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	choices, err := c.readableMCPKnowledge(ctx, tenant, account, ids)
	if err != nil {
		return nil, err
	}
	var missing, blocked []string
	for _, id := range ids {
		if enabled, ok := choices[id]; !ok {
			missing = append(missing, id)
		} else if !enabled {
			blocked = append(blocked, id)
		}
	}
	if len(missing) > 0 {
		return nil, &domain.MCPConsentError{Rejection: domain.Reject(422, "invalid_knowledge_bases", "Some knowledge bases are not available"), Details: map[string]any{"knowledge_base_ids": missing}}
	}
	if len(blocked) > 0 {
		return nil, &domain.MCPConsentError{Rejection: domain.Reject(422, "knowledge_base_agent_access_blocked", "Agent access is turned off for some knowledge bases"), Details: map[string]any{"knowledge_base_ids": blocked}}
	}
	return ids, nil
}
