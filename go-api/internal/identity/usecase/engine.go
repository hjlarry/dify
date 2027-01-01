package usecase

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

type WorkspaceEngine struct {
	WorkspaceID      string `json:"workspace_id"`
	Engine           string `json:"engine"`
	Preference       string `json:"preference"`
	Source           string `json:"source"`
	PendingApprovals int64  `json:"pending_approvals"`
}

// WorkspaceEngine reads the effective choice including any operator override.
// The browser sends its observed workspace on writes to guard against a
// concurrent account switch in another tab.
func (c *Console) WorkspaceEngine(ctx context.Context, actor domain.ConsoleSubject, workspace, choice string) (WorkspaceEngine, error) {
	var result WorkspaceEngine
	if actor.Role != "owner" && actor.Role != "admin" {
		return result, domain.ErrEngineManager
	}
	if workspace != actor.ID {
		return result, domain.Reject(409, "workspace_changed", "The active workspace has changed. Reload the workspace settings.")
	}
	if choice != "" {
		if choice != domain.GoEngine && choice != domain.ClassicEngine {
			return result, domain.Reject(400, "invalid_param", "Unknown workspace version.")
		}
		if err := c.Engines.Choose(ctx, actor, choice); err != nil {
			return result, err
		}
	}
	rules, err := c.Engines.Rules(ctx, actor.ID)
	if err != nil {
		return result, err
	}
	result.Engine, result.Source = rules.EngineFor(actor.ID)
	result.WorkspaceID = actor.ID
	result.Preference = rules.Preference
	result.PendingApprovals, err = c.Engines.PendingApprovals(ctx, actor.ID)
	return result, err
}

// WebRouteApp disambiguates reused site codes on upgraded installations.
// The actual WebApp handler still validates the full visitor session.
func (c *Console) WebRouteApp(code, token string) string {
	if code == "" || token == "" || c.Config.SecretKey == "" {
		return ""
	}
	claims, err := crypto.VerifyHS256JWT(token, c.Config.SecretKey, time.Now())
	if err != nil || claims["sub"] != webPurpose || claims["app_code"] != code {
		return ""
	}
	app, _ := claims["app_id"].(string)
	if uuid.Validate(app) != nil {
		return ""
	}
	return app
}

// RouteEngine is a read-only routing hint. The upstream must still authenticate
// the complete request. Any inconclusive decision keeps it on classic.
func (c *Console) RouteEngine(ctx context.Context, who domain.EngineIdentity) string {
	if who.Key == "" && (who.Kind != domain.EngineSite || who.AppID == "") {
		return domain.ClassicEngine
	}
	if who.Kind == domain.EngineAccount {
		id, err := c.verifiedAccount(who.Key, "", "", false)
		if err != nil {
			return domain.ClassicEngine
		}
		who.Key = id
	}
	tenant, err := c.Engines.RouteTenant(ctx, who)
	if err != nil || tenant == "" {
		return domain.ClassicEngine
	}
	rules, err := c.Engines.Rules(ctx, tenant)
	if err != nil {
		return domain.ClassicEngine
	}
	engine, _ := rules.EngineFor(tenant)
	return engine
}
