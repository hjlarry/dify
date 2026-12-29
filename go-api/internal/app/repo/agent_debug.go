package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Resolve the app while holding the Agent lock. An inline workflow Agent
// may need its private runtime app on first edit or debug.
func (e *agentEditor) resolveRuntime(ctx context.Context) error {
	if e.active.Scope == "workflow_only" && e.active.Backing == "" {
		head, err := e.q.AgentComposerHead(ctx, sqlc.AgentComposerHeadParams{Tenant: e.sc.Tenant, Agent: e.sc.Agent})
		if err != nil {
			return err
		}
		if err = e.ensureRuntimeApp(ctx, head.IdentityDoc); err != nil {
			return err
		}
	}
	app, err := e.q.AgentRuntimeApplication(ctx, sqlc.AgentRuntimeApplicationParams{Tenant: e.sc.Tenant, Agent: e.sc.Agent})
	if err != nil {
		return missing(err, domain.ErrAgentMissing)
	}
	e.sc.App = app
	return nil
}

// PrepareAgentDebug selects one draft and its current conversation together.
// A Build keeps the editor's thread and sandbox across turns. Starting a
// preview rotates just this editor's conversation, even on a shared draft.
func (s *Store) PrepareAgentDebug(ctx context.Context, sc domain.Scope, build bool, conversation string) (domain.AgentDebug, error) {
	var result domain.AgentDebug
	byApp := sc.Agent == ""
	if byApp {
		id, err := sqlc.New(s.Pool).RosterDebugAgent(ctx, sqlc.RosterDebugAgentParams{Tenant: sc.Tenant, App: sc.App})
		if err != nil {
			return result, missing(err, domain.ErrAgentMissing)
		}
		sc.Agent = id
	}
	err := s.editAgent(ctx, sc, func(e agentEditor) error {
		if byApp && (e.active.OwnerApp != sc.App || e.active.Scope != "roster" || e.active.Source != "agent_app" && e.active.Source != "imported") {
			return domain.ErrAgentMissing
		}
		if err := e.resolveRuntime(ctx); err != nil {
			return err
		}
		result.Agent, result.App = e.sc.Agent, e.sc.App
		if build {
			draft, err := e.draft(ctx, e.sc.Account)
			if err != nil {
				return missing(err, domain.ComposerError("Agent build draft not found"))
			}
			var b domain.AgentBuild
			if err := ensureBuildThread(ctx, e.q, e.sc, &b); err != nil {
				return err
			}
			result.Kind, result.ID, result.Conversation = "build_draft", draft.ID, b.Conversation
		} else {
			draft, err := e.ensureDraft(ctx, "")
			if err != nil {
				return err
			}
			result.Kind, result.ID = "draft", draft.ID
			if conversation == "" {
				if err = e.retirePreviews(ctx, draft, sc.Account); err != nil {
					return err
				}
				result.Conversation, err = startDebugThread(ctx, e.q, e.sc, "draft")
				if err != nil {
					return err
				}
			} else {
				current, err := e.q.AgentDebugThread(ctx, sqlc.AgentDebugThreadParams{Tenant: sc.Tenant, Agent: sc.Agent, App: e.sc.App, Account: sc.Account, DraftType: "draft"})
				if err != nil {
					return missing(err, domain.ErrDebugConversation)
				}
				result.Conversation = current.Conversation
			}
		}
		if conversation != "" && result.Conversation != conversation {
			return domain.ErrDebugConversation
		}
		return nil
	})
	if err != nil {
		return domain.AgentDebug{}, err
	}
	return result, nil
}
