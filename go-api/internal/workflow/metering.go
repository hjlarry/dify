package workflow

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/workflow/domain/metering"
)

func (s *Service) SandboxUsage(ctx context.Context, project string) (metering.State, error) {
	var state metering.State
	if !metering.ValidProject(project) {
		return state, metering.InvalidRequest
	}
	if !s.Metering.Enabled {
		return metering.State{Project: project}, nil
	}
	start, err := s.Metering.Activation(project)
	if err != nil {
		return state, err
	}
	return s.Runs.SandboxUsageState(ctx, project, start)
}

func (s *Service) SubmitSandboxUsage(ctx context.Context, project string, events []metering.Event) (metering.Counts, error) {
	var empty metering.Counts
	if !metering.ValidProject(project) || len(events) == 0 || len(events) > 100 {
		return empty, metering.InvalidRequest
	}
	for _, e := range events {
		if !e.Valid() {
			return empty, metering.InvalidRequest
		}
	}
	start, err := s.Metering.Activation(project)
	if err != nil {
		return empty, err
	}
	return s.Runs.IngestSandboxUsage(ctx, project, start, events)
}
