package conversation

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) agentRound(ctx context.Context, g generation, plan domain.AgentPlan) (domain.AgentRound, error) {
	r := domain.AgentRound{Index: 1, Query: g.Query}
	o := g.Owner()
	media, _, err := s.Workflows.PromptMedia(ctx, o, nil)
	if err != nil {
		return r, err
	}
	detail := g.Config.Upload.Image.Detail
	if plan.Vision {
		r.Query, err = media.Content(ctx, g.Query, g.Files, detail)
		if err != nil {
			return r, err
		}
	}
	if g.Fresh {
		return r, nil
	}
	turns, err := s.Workflows.History(ctx, o, g.Message, 500, s.Workflows.InputFiles(o))
	if err != nil {
		return r, err
	}
	ids := make([]string, len(turns))
	for i, t := range turns {
		ids[i] = t.ID
	}
	history, err := s.Store.Thoughts(ctx, g.Turn, ids)
	if err != nil {
		return r, err
	}
	for _, turn := range turns {
		var content any = turn.User
		if plan.Vision {
			content, err = media.Content(ctx, turn.User, turn.Files, detail)
			if err != nil {
				return r, err
			}
		}
		r.History = append(r.History, provider.Object{"role": "user", "content": content})
		r.History = append(r.History, plan.History(history[turn.ID], turn.Assistant)...)
	}
	return r, nil
}

func (s *Service) agentRequest(ctx context.Context, g generation, plan domain.AgentPlan, round domain.AgentRound) (provider.LLMRequest, error) {
	history := round.History
	round.History = nil
	req, err := plan.Request(g.Direct, round)
	if err != nil {
		return req, err
	}
	req.Model = g.model
	if len(history) > 0 {
		budget, err := provider.HistoryBudget(ctx, s.Workflows.Client, req, g.schema)
		if err != nil {
			return req, err
		}
		round.History, err = provider.AgentHistory(ctx, s.Workflows.Client, g.model, history, budget)
		if err != nil {
			return req, err
		}
		req, err = plan.Request(g.Direct, round)
		if err != nil {
			return req, err
		}
		req.Model = g.model
	}
	err = provider.FitOutput(ctx, s.Workflows.Client, &req, g.schema)
	return req, err
}
