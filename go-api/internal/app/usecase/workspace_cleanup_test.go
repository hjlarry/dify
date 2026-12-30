package usecase

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

type cleanupProbe struct {
	domain.Store
	calls                                 []string
	listErr, appErr, datasetErr, agentErr error
}

func (p *cleanupProbe) WorkspaceCleanupApps(_ context.Context, tenant string) ([]string, error) {
	p.calls = append(p.calls, "apps "+tenant)
	return []string{"a", "b"}, nil
}
func (p *cleanupProbe) WorkspaceDatasetIDs(_ context.Context, tenant string) ([]string, error) {
	p.calls = append(p.calls, "data "+tenant)
	return []string{"x", "y"}, p.listErr
}
func (p *cleanupProbe) RemoveWorkspaceApp(_ context.Context, tenant, id string) error {
	p.calls = append(p.calls, id+" "+tenant)
	if id == "a" {
		return p.appErr
	}
	return nil
}
func (p *cleanupProbe) RemoveWorkspaceDataset(_ context.Context, tenant, id string) error {
	p.calls = append(p.calls, id+" "+tenant)
	if id == "x" {
		return p.datasetErr
	}
	return nil
}
func (p *cleanupProbe) RetireWorkspaceAgents(_ context.Context, tenant string) error {
	p.calls = append(p.calls, "agents "+tenant)
	return p.agentErr
}
func TestWorkspaceCleanupFailures(t *testing.T) {
	p := &cleanupProbe{listErr: errors.New("list"), appErr: errors.New("a"), datasetErr: errors.New("x"), agentErr: errors.New("agent")}
	s := &Service{Apps: p}
	if err := s.CleanupWorkspace(t.Context(), "w", p); !errors.Is(err, p.listErr) || !slices.Equal(p.calls, []string{"apps w", "data w"}) {
		t.Fatal(p.calls, err)
	}
	p.calls = nil
	p.listErr = nil
	err := s.CleanupWorkspace(t.Context(), "w", p)
	if !errors.Is(err, p.appErr) || !errors.Is(err, p.datasetErr) || !errors.Is(err, p.agentErr) || !slices.Equal(p.calls, []string{"apps w", "data w", "a w", "b w", "x w", "y w", "agents w"}) {
		t.Fatal(p.calls, err)
	}
}
