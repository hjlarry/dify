package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type upgradeDeliveries struct {
	initialAccess
	jobs     []domain.UpgradeStep
	settled  []domain.UpgradeOutcome
	firstErr error
}

func (s *upgradeDeliveries) ClaimUpgrade(context.Context) (*domain.UpgradeStep, error) {
	if len(s.jobs) == 0 {
		return nil, nil
	}
	j := s.jobs[0]
	s.jobs = s.jobs[1:]
	return &j, nil
}

func (s *upgradeDeliveries) SettleUpgrade(_ context.Context, _ domain.UpgradeStep, out domain.UpgradeOutcome) error {
	s.settled = append(s.settled, out)
	if len(s.settled) == 1 {
		return s.firstErr
	}
	return nil
}

func TestUpgradeWorkerCheckpoints(t *testing.T) {
	store := &upgradeDeliveries{firstErr: domain.ErrLifecycleLease, jobs: []domain.UpgradeStep{
		{Stage: "waiting_for_space", Control: "space", SpaceState: "provisioning"},
		{Stage: "waiting_for_space", Control: "space", SpaceState: "active", TotalSources: 1},
		{Stage: "finalizing", TotalDocuments: 2, CompletedDocuments: 1},
		{Stage: "finalizing", TotalDocuments: 2, CompletedDocuments: 2},
	}}
	s := &Service{Store: store}
	if err := s.RunUpgrades(t.Context(), 2, nil); err != nil || len(store.settled) != 2 || !store.settled[0].Pending || store.settled[1].Next != "creating_sources" {
		t.Fatal(store.settled, err)
	}
	if err := s.RunUpgrades(t.Context(), 4, nil); err != nil || len(store.settled) != 4 || store.settled[2].Failure != "KnowledgeFSUpgradeError" || store.settled[2].Next != "" || store.settled[3].Next != "completed" {
		t.Fatal(store.settled, err)
	}
	fatal := errors.New("settlement failed")
	store.firstErr, store.settled, store.jobs = fatal, nil, []domain.UpgradeStep{{Stage: "unrecognized"}, {Stage: "finalizing"}}
	if err := s.RunUpgrades(t.Context(), 2, nil); !errors.Is(err, fatal) || len(store.jobs) != 1 || len(store.settled) != 1 || store.settled[0].Failure == "" {
		t.Fatal(err, store.settled)
	}
}
