package repo

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) CallRelease(ctx context.Context, p domain.CallParent, target domain.CallTarget, pin string) (domain.CallRelease, error) {
	var empty domain.CallRelease
	if !p.Valid() || target.Kind != "dify" || target.ID == p.Agent || !slices.Contains(p.Config.Targets, target) || pin != "" && uuid.Validate(pin) != nil {
		return empty, domain.ErrCallUnavailable
	}
	row, err := sqlc.New(s.Pool).AgentCallRelease(ctx, sqlc.AgentCallReleaseParams{Tenant: p.Tenant, Agent: target.ID, Pin: pin})
	if err != nil {
		return empty, noRow(err, domain.ErrCallUnavailable)
	}
	soul, err := domain.ParseAgentSoul(row.ConfigSnapshot)
	if err != nil {
		return empty, domain.ErrCallUnavailable
	}
	return domain.CallRelease{Agent: target.ID, App: row.App, Creator: row.Creator, Name: row.Name, Snapshot: row.VersionID, Summary: row.Summary, Home: row.Home, Config: row.ConfigSnapshot, Soul: soul, SkillIDs: row.Skills}, nil
}
