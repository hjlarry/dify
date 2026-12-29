package conversation

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// KnowledgeFS sessions keep the original execution context, which omits
// the native run. For asynchronous reports remember only the verified call
// ID, never the token, and recheck the actor and bindings at delivery.
func (s *Service) agentSpaceScope(ctx context.Context, r domain.AgentSpaceScope, live bool, receipt string) (knowledge.SpacePrincipal, string, error) {
	var empty knowledge.SpacePrincipal
	if len(r.Bindings) == 0 || len(r.Bindings) > 10 {
		return empty, "", knowledge.ErrSpaceRequest
	}
	if s.Workflows.Knowledge == nil || s.Workflows.Knowledge.Spaces == nil {
		return empty, "", knowledge.ErrSpaceDisabled
	}
	c := r.Context
	temporary := c.Temporary != nil || receipt != "" && c.Snapshot == ""
	p, err := r.Principal(temporary)
	if err != nil {
		return empty, "", err
	}
	var soul run.AgentSoul
	if receipt == "" && !temporary {
		soul, err = s.Store.AgentSpaceOwner(ctx, c.AgentCaller)
		if err == nil && live {
			_, err = s.Store.AgentAccess(ctx, c.AgentCaller)
		}
	}
	if err != nil || receipt != "" || temporary {
		id := run.ChildIdentity{ID: receipt}
		if t := c.Temporary; t != nil {
			if receipt != "" || !run.CallUUID(t.ID) || !run.CallUUID(t.Token) {
				return empty, "", knowledge.ErrSpaceContext
			}
			id = run.ChildIdentity{ID: t.ID, Token: t.Token, Run: t.Run}
		}
		child, err := s.Workflows.ChildContext(ctx, c.Tenant, c.App, c.Conversation, id, !live)
		if err != nil || temporary != (child.Plan != nil) {
			return empty, "", knowledge.ErrSpaceContext
		}
		if _, err := matchChild(c.AgentCaller, child); err != nil {
			return empty, "", knowledge.ErrSpaceContext
		}
		if p.Role == "end-user" {
			p.SourceApp = child.RootApp
		}
		receipt = child.Work.ID
		soul = child.Soul
		if v := child.Plan; v != nil {
			if c.ModeName != v.Mode {
				return empty, "", knowledge.ErrSpaceContext
			}
			soul.Knowledge.Spaces = v.Spaces
		}
	}
	expected, err := knowledge.AgentSpaces(soul.Knowledge.Spaces, soul.Knowledge.Sets)
	if err != nil || len(expected) != len(r.Bindings) {
		return empty, "", knowledge.ErrSpaceConfig
	}
	for i, b := range r.Bindings {
		if !b.Normalize() {
			return empty, "", knowledge.ErrSpaceRequest
		}
		if !b.Same(r.Bindings[i]) || !b.Same(expected[i]) {
			return empty, "", knowledge.ErrSpaceConfig
		}
	}
	return p, receipt, nil
}

func (s *Service) PrepareAgentSpace(ctx context.Context, r domain.AgentSpaceRequest) (object, error) {
	if !r.Command.Valid() || r.Citation != nil && !r.Citation.Valid() {
		return nil, knowledge.ErrSpaceRequest
	}
	p, _, err := s.agentSpaceScope(ctx, r.AgentSpaceScope, true, "")
	if err != nil {
		return nil, err
	}
	return s.Workflows.Knowledge.Spaces.Prepare(ctx, p, r.Bindings, r.Command, r.Citation, r.Vision)
}
