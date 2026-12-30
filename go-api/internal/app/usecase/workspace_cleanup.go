package usecase

import (
	"context"
	"errors"
	"fmt"
)

type WorkspaceDatasets interface {
	WorkspaceDatasetIDs(ctx context.Context, tenant string) ([]string, error)
	RemoveWorkspaceDataset(ctx context.Context, tenant, id string) error
}

// CleanupWorkspace snapshots both lists before any mutations. Each resource
// commits independently so that a retry can pick up just the outstanding work.
func (s *Service) CleanupWorkspace(ctx context.Context, tenant string, datasets WorkspaceDatasets) error {
	apps, err := s.Apps.WorkspaceCleanupApps(ctx, tenant)
	if err != nil {
		return err
	}
	ids, err := datasets.WorkspaceDatasetIDs(ctx, tenant)
	if err != nil {
		return err
	}
	var failures []error
	for _, id := range apps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.Apps.RemoveWorkspaceApp(ctx, tenant, id); err != nil {
			failures = append(failures, fmt.Errorf("app %s: %w", id, err))
		}
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := datasets.RemoveWorkspaceDataset(ctx, tenant, id); err != nil {
			failures = append(failures, fmt.Errorf("dataset %s: %w", id, err))
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.Apps.RetireWorkspaceAgents(ctx, tenant); err != nil {
		failures = append(failures, fmt.Errorf("agents: %w", err))
	}
	return errors.Join(failures...)
}
