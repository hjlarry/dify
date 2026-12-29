package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func homeFailure(err error) error {
	if errors.Is(err, run.ErrAgentBinding) {
		return domain.ErrBuildSandbox
	}
	code, status, msg := "agent_home_snapshot_create_failed", 502, "Failed to capture the Agent Home Snapshot."
	var reported *run.AgentHomeFailure
	if errors.As(err, &reported) {
		if reported.TooLarge {
			code, status, msg = "agent_home_snapshot_too_large", 413, "The Agent Home Snapshot exceeds the configured size limit."
		}
		if reported.Message != "" {
			msg = reported.Message
		}
	}
	return identity.Reject(status, code, msg)
}

func (s *Service) ApplyBuild(ctx context.Context, sc domain.Scope) (domain.AgentDraft, error) {
	var empty domain.AgentDraft
	source, err := s.Apps.PrepareBuildApply(ctx, sc)
	if err != nil {
		return empty, err
	}
	c, err := domain.StoredComposer(source.Config)
	if err != nil {
		return empty, err
	}
	if err = c.ValidatePublish(); err != nil {
		return empty, err
	}
	if err = s.checkAgentTools(ctx, sc, c).RequireValid(); err != nil {
		return empty, err
	}
	if err = s.Apps.CheckComposerApps(ctx, sc.Tenant, c.ToolApps); err != nil {
		return empty, err
	}
	if err = s.validateDatasets(ctx, sc, c); err != nil {
		return empty, err
	}
	if err = s.authorizeComposer(ctx, sc, c); err != nil {
		return empty, err
	}
	if source.Binding == "" {
		return empty, domain.ErrBuildSandbox
	}
	if s.AgentHomes == nil {
		return empty, homeFailure(run.ErrAgentUnavailable)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return empty, err
	}
	ref, err := s.AgentHomes.CheckpointHome(ctx, run.AgentHomeRequest{Tenant: sc.Tenant, Agent: sc.Agent, ID: id.String(), BindingRef: source.Ref})
	if err != nil {
		return empty, homeFailure(err)
	}
	var home domain.BuildHome
	if ref != "" {
		home = domain.BuildHome{ID: id.String(), Ref: ref}
	}
	draft, err := s.Apps.ApplyBuild(ctx, sc, source, home)
	if err != nil && ref != "" {
		if errors.Is(err, domain.ErrApplyCommit) {
			slog.WarnContext(ctx, "retaining Agent Home after uncertain apply commit", "agent", sc.Agent, "snapshot", home.ID)
		} else {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if s.AgentHomes.DeleteHome(cleanup, ref) != nil {
				slog.WarnContext(cleanup, "could not delete rejected Agent Home", "agent", sc.Agent, "snapshot", home.ID)
			}
		}
	}
	return draft, err
}
