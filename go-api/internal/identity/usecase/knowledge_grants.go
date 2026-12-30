package usecase

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) myKnowledgeGrant(ctx context.Context, sc domain.ConsoleSubject, id string) (domain.KnowledgeGrant, error) {
	grants, err := c.Accounts.KnowledgeGrants(ctx, sc.ID, sc.AccountID)
	if err != nil {
		return domain.KnowledgeGrant{}, err
	}
	for _, grant := range grants {
		if grant.ID == id {
			return grant, nil
		}
	}
	return domain.KnowledgeGrant{}, domain.ErrKnowledgeGrant
}

func (c *Console) IssueKnowledgeToken(ctx context.Context, sc domain.ConsoleSubject, name string, ids []string, days *int) (domain.KnowledgeGrant, string, error) {
	var empty domain.KnowledgeGrant
	if !c.Config.KnowledgeFS || c.Config.DisableKnowledgeMCP {
		return empty, "", domain.Reject(404, "agent_access_unavailable", "MCP connections are not enabled")
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return empty, "", domain.Reject(422, "invalid_name", "Give the token a name of at most 100 characters")
	}
	var expiry *time.Time
	if days != nil {
		if *days < 1 || *days > 365 {
			return empty, "", domain.Reject(422, "invalid_expiry", "expires_in_days must be null or between 1 and 365")
		}
		end := time.Now().UTC().AddDate(0, 0, *days)
		expiry = &end
	}
	controls, err := c.CheckMCPKnowledge(ctx, sc.ID, sc.AccountID, ids)
	if err != nil {
		return empty, "", err
	}
	tokens, secrets, err := c.mintMCP()
	if err != nil {
		return empty, "", err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return empty, "", err
	}
	g := domain.KnowledgeGrant{
		MCPConnection: domain.MCPConnection{ID: id.String(), Name: name, Workspace: sc.ID, ExpiresAt: expiry},
		Account:       sc.AccountID, Controls: controls, Hint: tokens.Access[len(tokens.Access)-4:],
	}
	if err = c.Accounts.CreateKnowledgeToken(ctx, g, secrets.AccessDigest); err != nil {
		return empty, "", err
	}
	slog.InfoContext(ctx, "Knowledge connection created", "audit", true, "grant_id", g.ID, "account_id", g.Account, "tenant_id", g.Workspace, "kind", "personal")
	g, err = c.myKnowledgeGrant(ctx, sc, g.ID)
	if err != nil {
		return empty, "", err
	}
	return g, tokens.Access, nil
}

func knowledgeAdmin(sc domain.ConsoleSubject) bool { return sc.Role == "owner" || sc.Role == "admin" }

func (c *Console) WorkspaceKnowledgeGrants(ctx context.Context, sc domain.ConsoleSubject, update *bool) ([]domain.KnowledgeGrant, bool, error) {
	if !knowledgeAdmin(sc) {
		return nil, false, domain.Reject(403, "permission_denied", "Only workspace admins can do this")
	}
	if update != nil {
		if err := c.Accounts.SetKnowledgeAgentAccess(ctx, sc.ID, sc.AccountID, *update); err != nil {
			return nil, false, err
		}
	}
	enabled, err := c.Accounts.MCPKnowledgeSwitch(ctx, sc.ID)
	if err != nil {
		return nil, false, err
	}
	rows, err := c.Accounts.KnowledgeGrants(ctx, sc.ID, "")
	return rows, enabled, err
}

func (c *Console) ChangeKnowledgeGrant(ctx context.Context, sc domain.ConsoleSubject, grant string, controls []string, disconnect bool) (domain.KnowledgeGrant, error) {
	var empty domain.KnowledgeGrant
	id, err := uuid.Parse(grant)
	if err != nil {
		return empty, domain.ErrKnowledgeGrant
	}
	owner, err := c.Accounts.KnowledgeOwner(ctx, sc.ID, id.String())
	if err != nil {
		return empty, err
	}
	if disconnect {
		if owner.Account != sc.AccountID && !knowledgeAdmin(sc) {
			return empty, domain.Reject(403, "permission_denied", "Only the owner or a workspace admin can disconnect this")
		}
		resource, _ := c.mcpResource(domain.KnowledgeResource)
		err = c.DisconnectMCP(ctx, owner.Account, id.String(), resource.Paths())
		if errors.Is(err, domain.ErrMCPConnection) {
			err = domain.ErrKnowledgeGrant
		}
		return empty, err
	}
	if err = owner.CanEdit(sc.AccountID); err != nil {
		return empty, err
	}
	selected, err := c.validateKnowledgeSelection(ctx, sc.ID, sc.AccountID, controls)
	if err != nil {
		return empty, err
	}
	if err = c.Accounts.SetKnowledgeSelection(ctx, sc.ID, sc.AccountID, id.String(), selected); err != nil {
		return empty, err
	}
	return c.myKnowledgeGrant(ctx, sc, id.String())
}
