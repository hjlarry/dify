package usecase

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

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
	return c.visibleKnowledgeChoices(ctx, tenant, account, choices)
}

type KnowledgeFileAccess struct {
	WorkspaceEnabled, Visible, Blocked bool
}

// OpenKnowledgeSwitches runs after workspace authorization and before CLI
// parameter validation. Only a member who can read a disabled base may learn
// that it was disabled. The read still requires a fresh grant of its own.
func (c *Console) OpenKnowledgeSwitches(ctx context.Context, tenant, account, id string) (KnowledgeFileAccess, error) {
	enabled, err := c.Accounts.MCPKnowledgeSwitch(ctx, tenant)
	result := KnowledgeFileAccess{WorkspaceEnabled: enabled}
	if err != nil || !enabled {
		return result, err
	}
	choices, err := c.Accounts.MCPKnowledgeChoices(ctx, tenant, account, []string{id})
	if err != nil || len(choices) != 1 || choices[0].ID != id {
		return result, err
	}
	if choices[0].Enabled {
		result.Visible = true
		return result, nil
	}
	readable, err := c.visibleKnowledgeChoices(ctx, tenant, account, choices)
	_, result.Visible = readable[id]
	result.Blocked = result.Visible
	return result, err
}

func (c *Console) visibleKnowledgeChoices(ctx context.Context, tenant, account string, choices []domain.MCPKnowledgeChoice) (map[string]bool, error) {
	var err error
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
			slog.WarnContext(ctx, "knowledge space permissions unavailable during agent authorization", "tenant", tenant)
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
		return nil, domain.ErrKnowledgeAccessOff
	}
	return c.validateKnowledgeSelection(ctx, tenant, account, selected)
}
func (c *Console) validateKnowledgeSelection(ctx context.Context, tenant, account string, selected []string) ([]string, error) {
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

func (c *Console) KnowledgeBearer(ctx context.Context, token string) (domain.KnowledgeConnection, error) {
	var empty domain.KnowledgeConnection
	digest := domain.OAuthDigest(token)
	if err := c.limitBearer(ctx, digest); err != nil {
		return empty, err
	}
	if !strings.HasPrefix(token, "dfoa_") && !strings.HasPrefix(token, "dfok_") {
		return empty, domain.ErrKnowledgeToken
	}
	b, err := c.Accounts.OAuthBearer(ctx, domain.OAuthCredential{Digest: digest, Resource: domain.KnowledgeResource, AllowGrants: true})
	if errors.Is(err, domain.ErrBearerInvalid) {
		return empty, domain.ErrKnowledgeToken
	}
	if err != nil {
		return empty, err
	}
	conn, err := c.Accounts.KnowledgeConnection(ctx, b.Token, digest)
	if err != nil {
		return empty, err
	}
	if !conn.Enabled {
		return empty, domain.ErrKnowledgeAccessOff
	}
	return conn, nil
}

// Resolve each call against live permissions. A grant can narrow visibility,
// but it can never restore access lost since consent.
func (c *Console) AllowedKnowledge(ctx context.Context, conn domain.KnowledgeConnection, requested string) ([]string, error) {
	controls := conn.Controls
	if requested != "" {
		if !slices.Contains(controls, requested) {
			return nil, nil
		}
		controls = []string{requested}
	}
	if len(controls) == 0 {
		return nil, nil
	}
	visible, err := c.readableMCPKnowledge(ctx, conn.Tenant, conn.Account, controls)
	if err != nil {
		return nil, err
	}
	allowed := make([]string, 0, len(controls))
	for _, id := range controls {
		if visible[id] {
			allowed = append(allowed, id)
		}
	}
	return allowed, nil
}
