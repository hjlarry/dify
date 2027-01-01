package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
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
