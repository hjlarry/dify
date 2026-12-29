package conversation

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) agentSpaceScope(ctx context.Context, r domain.AgentSpaceScope, live bool) (knowledge.SpacePrincipal, error) {
	var empty knowledge.SpacePrincipal
	if len(r.Bindings) == 0 || len(r.Bindings) > 10 {
		return empty, knowledge.ErrSpaceRequest
	}
	if s.Workflows.Knowledge == nil || s.Workflows.Knowledge.Spaces == nil {
		return empty, knowledge.ErrSpaceDisabled
	}
	p, err := r.Principal()
	if err != nil {
		return empty, err
	}
	c := r.Context.AgentCaller
	if live {
		if _, err = s.Store.AgentAccess(ctx, c); err != nil {
			return empty, knowledge.ErrSpaceContext
		}
	}
	soul, err := s.Store.AgentSpaceOwner(ctx, c)
	if err != nil {
		return empty, err
	}
	expected, err := knowledge.AgentSpaces(soul.Knowledge.Spaces, soul.Knowledge.Sets)
	if err != nil || len(expected) != len(r.Bindings) {
		return empty, knowledge.ErrSpaceConfig
	}
	for i, b := range r.Bindings {
		if !b.Normalize() {
			return empty, knowledge.ErrSpaceRequest
		}
		if !b.Same(r.Bindings[i]) || !b.Same(expected[i]) {
			return empty, knowledge.ErrSpaceConfig
		}
	}
	return p, nil
}
func (s *Service) PrepareAgentSpace(ctx context.Context, r domain.AgentSpaceRequest) (object, error) {
	if !r.Command.Valid() || r.Citation != nil && !r.Citation.Valid() {
		return nil, knowledge.ErrSpaceRequest
	}
	p, err := s.agentSpaceScope(ctx, r.AgentSpaceScope, true)
	if err != nil {
		return nil, err
	}
	return s.Workflows.Knowledge.Spaces.Prepare(ctx, p, r.Bindings, r.Command, r.Citation, r.Vision)
}
