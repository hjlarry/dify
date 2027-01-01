package usecase

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// Agent scenes use the Agent resource ID, even when their data lives in
// an ordinary App table. Creation is authorized at workspace scope.
func (s *Service) AgentAccess(ctx context.Context, sc domain.Scope, scene string, edit bool) error {
	sub, ok := identity.Console(ctx)
	if !ok || sub.ID != sc.Tenant || sub.AccountID != sc.Account {
		return identity.ErrSession
	}
	if sc.Agent != "" && uuid.Validate(sc.Agent) != nil {
		return domain.ErrAgentMissing
	}
	if !s.Auth.Config.RBACEnabled {
		if edit && sub.Role != "owner" && sub.Role != "admin" && sub.Role != "editor" {
			return domain.ErrForbidden
		}
		return nil
	}
	kind := ""
	if sc.Agent != "" {
		kind = "agent"
	}
	ok, err := s.Auth.Enterprise.CheckAccess(ctx, sc.Tenant, sc.Account, scene, kind, sc.Agent)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrForbidden
	}
	return nil
}

func (s *Service) CreateAgent(ctx context.Context, sc domain.Scope, m domain.AgentMetadata) (domain.Scope, error) {
	if err := m.Validate(); err != nil {
		return domain.Scope{}, err
	}
	if err := s.CheckCreation(ctx, sc.Tenant); err != nil {
		return domain.Scope{}, err
	}
	created, err := s.Apps.CreateAgent(ctx, sc, m)
	if err != nil {
		return domain.Scope{}, err
	}
	return created, s.agentCreated(ctx, created)
}

func (s *Service) agentCreated(ctx context.Context, created domain.Scope) error {
	if s.Auth.Config.RBACEnabled {
		if err := s.initAgentAccess(ctx, created); err != nil {
			slog.WarnContext(ctx, "agent creator access synchronization failed", "agent_id", created.Agent)
		}
	}
	if s.Auth.Config.BillingEnabled {
		return s.Auth.Sessions.InvalidateBilling(ctx, created.Tenant)
	}
	return nil
}

func (s *Service) initAgentAccess(ctx context.Context, sc domain.Scope) error {
	target := commercial.AccessTarget{Tenant: sc.Tenant, Actor: sc.Account, Kind: "agent", Resource: sc.Agent}
	bind := func() error { return s.Auth.Enterprise.SyncCreator(ctx, sc.Tenant, sc.Account, "agent", sc.Agent) }
	if s.Auth.Config.RBACAgentAutoInclude {
		if err := bind(); err != nil {
			return err
		}
		_, err := s.Auth.UpdateWhitelist(ctx, target, true)
		return err
	}
	if _, err := s.Auth.UpdateWhitelist(ctx, target, false); err != nil {
		return err
	}
	return bind()
}

func (s *Service) AgentDetail(ctx context.Context, sc domain.Scope) (domain.View, error) {
	sub, ok := identity.Console(ctx)
	if !ok || sub.ID != sc.Tenant || sub.AccountID != sc.Account {
		return nil, identity.ErrSession
	}
	perms, err := s.Auth.Permissions(ctx, sub, commercial.Resources{Agent: sc.Agent})
	if err != nil {
		return nil, err
	}
	sc.App, err = s.Apps.AgentRuntimeApplication(ctx, sc.Tenant, sc.Agent)
	if err != nil {
		return nil, err
	}
	page, err := s.Apps.Read(ctx, sc, domain.Filter{Page: 1, Limit: 1, Mode: "agent", Unrestricted: true})
	if errors.Is(err, domain.ErrMissing) {
		return nil, domain.ErrAgentMissing
	}
	if err != nil {
		return nil, err
	}
	if len(page.Data) != 1 {
		return nil, domain.ErrAgentMissing
	}
	b, err := s.Apps.AgentBuild(ctx, sc)
	if err != nil {
		return nil, err
	}
	doc := page.Data[0]
	maskLegacyTools(doc)
	doc["id"], doc["backing_app_id"], doc["hidden_app_backed"] = sc.Agent, sc.App, b.AppID != sc.App
	if b.AppID != "" {
		doc["app_id"] = b.AppID
	}
	doc["role"], doc["access_ready"] = b.Role, b.Ready
	doc["debug_conversation_id"], doc["debug_conversation_has_messages"], doc["debug_conversation_message_count"] = b.Conversation, b.Messages > 0, b.Messages
	doc["permission_keys"] = append([]string{}, perms.Agent.For(sc.Agent)...)
	delete(doc, "bound_agent_id")
	return doc, nil
}

func (s *Service) callVisibility(ctx context.Context) domain.Filter {
	sub, ok := identity.Console(ctx)
	manager := ok && s.Auth.Config.ExternalAgents.Enabled && (sub.Role == "owner" || sub.Role == "admin")
	return domain.Filter{Unrestricted: true, ManageExternal: manager, AllowExternalCalls: manager || ok && s.Auth.Config.ExternalAgents.Enabled && sub.Role == "editor"}
}

func (s *Service) AgentVisibility(ctx context.Context, sc domain.Scope, f *domain.Filter) (commercial.ResourcePermissions, error) {
	sub, ok := identity.Console(ctx)
	if !ok || sub.ID != sc.Tenant || sub.AccountID != sc.Account {
		return commercial.ResourcePermissions{}, identity.ErrSession
	}
	p, err := s.Auth.Permissions(ctx, sub, commercial.Resources{})
	if err != nil {
		return p.Agent, err
	}
	v, err := s.Auth.VisibleAgents(ctx, sub, p)
	if err != nil {
		return p.Agent, err
	}
	f.Permitted, f.Unrestricted = v.IDs, v.All
	access := s.callVisibility(ctx)
	f.AllowExternalCalls, f.ManageExternal = access.AllowExternalCalls, access.ManageExternal
	return p.Agent, nil
}

func (s *Service) AgentList(ctx context.Context, sc domain.Scope, f domain.Filter) (domain.AgentPage, error) {
	perms, err := s.AgentVisibility(ctx, sc, &f)
	if err != nil {
		return domain.AgentPage{}, err
	}
	page, err := s.Apps.AgentApps(ctx, sc, f)
	if err != nil {
		return page, err
	}
	for _, item := range page.Data {
		id, _ := item["id"].(string)
		item["permission_keys"] = append([]string{}, perms.For(id)...)
		maskLegacyTools(item)
	}
	return page, nil
}

func (s *Service) CopyAgent(ctx context.Context, sc domain.Scope, input domain.AgentCopy) (domain.View, error) {
	if err := s.CheckCreation(ctx, sc.Tenant); err != nil {
		return nil, err
	}
	created, err := s.Apps.CopyAgent(ctx, sc, input)
	if err != nil {
		return nil, err
	}
	if err = s.agentCreated(ctx, created); err != nil {
		return nil, err
	}
	return s.AgentDetail(ctx, created)
}

func (s *Service) RotateAgentPAT(ctx context.Context, sc domain.Scope, enabled bool) (domain.AgentPATStatus, error) {
	var issue domain.IssueAgentPAT
	if enabled {
		issue = func(name string) (identity.PersonalCreation, string, error) {
			return s.Auth.PrepareAgentPAT(sc.Account, name)
		}
	}
	return s.Apps.RotateAgentPAT(ctx, sc, issue)
}
