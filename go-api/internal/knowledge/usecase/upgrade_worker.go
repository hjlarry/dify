package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// One delivery performs one checkpoint. A receipt expires 60 seconds
// after the execution budget, leaving time to record the outcome.
func (s *Service) RunUpgrades(ctx context.Context, batch int, catalog ModelCatalog) error {
	for range batch {
		j, err := s.Store.ClaimUpgrade(ctx)
		if err != nil || j == nil {
			return err
		}
		work, cancel := context.WithTimeout(ctx, 10*time.Minute)
		out := s.upgradeStep(work, catalog, *j)
		timedOut := errors.Is(work.Err(), context.DeadlineExceeded)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if timedOut {
			out = domain.UpgradeFailure("KnowledgeFS upgrade checkpoint timed out")
		}
		if err = s.Store.SettleUpgrade(ctx, *j, out); err != nil && !errors.Is(err, domain.ErrLifecycleLease) {
			return err
		}
	}
	return nil
}

func (s *Service) upgradeStep(ctx context.Context, catalog ModelCatalog, j domain.UpgradeStep) domain.UpgradeOutcome {
	switch j.Stage {
	case "validating":
		return s.createUpgradeSpace(ctx, catalog, j)
	case "waiting_for_space":
		return waitUpgradeSpace(j)
	case "creating_sources":
		return s.createUpgradeSource(ctx, j)
	case "submitting_documents":
		return s.submitUpgradeDocument(ctx, j)
	case "migrating_access":
		return s.migrateUpgradeAccess(ctx, j)
	case "finalizing":
		return j.Finalize()
	default:
		return domain.UpgradeFailure("Unknown upgrade checkpoint")
	}
}
