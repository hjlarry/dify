package conversation

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// The run may already be terminal when the Agent sends its ledger. Recheck
// its actor and immutable configuration both now and before each delivery.
func (s *Service) QueueInvestigation(ctx context.Context, r domain.AgentInvestigation) error {
	jobs, err := r.Split()
	if err != nil {
		return err
	}
	_, receipt, err := s.agentSpaceScope(ctx, r.AgentSpaceScope, false, "")
	if err != nil {
		return err
	}
	for i := range jobs {
		jobs[i].Child = receipt
	}
	return s.Store.QueueInvestigations(ctx, jobs)
}

func (s *Service) deliverInvestigation(ctx context.Context, j domain.InvestigationJob) error {
	p, _, err := s.agentSpaceScope(ctx, j.AgentSpaceScope, false, j.Child)
	if err != nil {
		return err
	}
	for _, b := range j.Bindings {
		if b.Control == j.Control {
			return s.Workflows.Knowledge.CaptureInvestigation(ctx, p, j.Control, j.Report)
		}
	}
	return knowledge.ErrUnboundSpace
}

func (s *Service) RunInvestigation(ctx context.Context) (bool, error) {
	lease, err := s.Store.ClaimInvestigation(ctx)
	if lease == nil || err != nil {
		return false, err
	}
	outcome := "failed"
	if lease.Attempt <= 4 {
		// The remote operation can take up to 120s. Keep time for settlement
		// inside the 180s lease even when the remote server stalls.
		work, cancel := context.WithTimeout(ctx, 150*time.Second)
		err = s.deliverInvestigation(work, lease.Job)
		cancel()
		var refusal *identity.Rejection
		switch {
		case err == nil:
			outcome = "sent"
		case errors.Is(err, knowledge.ErrInvestigationRejected) || errors.As(err, &refusal) && refusal.Status < 500:
			outcome = "rejected"
		default:
			outcome = "ready"
		}
	}
	return true, s.Store.SettleInvestigation(ctx, lease, outcome)
}

func (s *Service) RunInvestigations(ctx context.Context, logger *slog.Logger) error {
	for ctx.Err() == nil {
		found, err := s.RunInvestigation(ctx)
		if err == nil && found {
			continue
		}
		if err != nil && ctx.Err() == nil {
			logger.Warn("could not claim or finalize agent investigation")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return ctx.Err()
}
