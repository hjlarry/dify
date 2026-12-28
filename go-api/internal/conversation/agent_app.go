package conversation

import (
	"context"
	"strings"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type agentGeneration struct {
	domain.Direct
	version             domain.AgentVersion
	soul                run.AgentSoul
	trace, traceSession string
}

func (s *Service) prepareAgent(ctx context.Context, r domain.Request) (agentGeneration, error) {
	var g agentGeneration
	if r.Mode != "agent" || len(r.Override) > 0 || strings.TrimSpace(strings.ReplaceAll(r.Query, "\x00", "")) == "" {
		return g, domain.ErrInvalid
	}
	t, _, err := s.Store.Prepare(ctx, r)
	if err != nil {
		return g, err
	}
	g.version, err = s.Store.AgentVersion(ctx, t)
	if err != nil {
		return g, usecase.DirectFailure(err)
	}
	g.soul, err = run.ParseAgentSoul(g.version.Config)
	if err != nil {
		return g, domain.ErrConfig
	}
	config, legacy, err := s.Store.ModelConfig(ctx, t, "")
	if err != nil {
		return g, err
	}
	t.ModelConfig = config
	raw, err := domain.AgentFeatures(g.soul, legacy)
	if err != nil {
		return g, err
	}
	g.trace, g.traceSession = r.Trace, r.TraceSession
	g.Direct, err = s.prepareForm(ctx, domain.Direct{Turn: t}, r, raw)
	return g, err
}
