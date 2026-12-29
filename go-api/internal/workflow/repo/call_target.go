package repo

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) CallRelease(ctx context.Context, p domain.CallParent, target domain.CallTarget, pin string) (domain.CallRelease, error) {
	return callRelease(ctx, sqlc.New(s.Pool), p, target, pin)
}

func callRelease(ctx context.Context, q *sqlc.Queries, p domain.CallParent, target domain.CallTarget, pin string) (domain.CallRelease, error) {
	var empty domain.CallRelease
	if !p.Valid() || target.Kind != "dify" || target.ID == p.Agent || !slices.Contains(p.Config.Targets, target) || pin != "" && uuid.Validate(pin) != nil {
		return empty, domain.ErrCallUnavailable
	}
	row, err := q.AgentCallRelease(ctx, sqlc.AgentCallReleaseParams{Tenant: p.Tenant, Agent: target.ID, Pin: pin})
	if err != nil {
		return empty, noRow(err, domain.ErrCallUnavailable)
	}
	soul, err := domain.ParseAgentSoul(row.ConfigSnapshot)
	if err != nil {
		return empty, domain.ErrCallUnavailable
	}
	return domain.CallRelease{Agent: target.ID, App: row.App, Creator: row.Creator, Name: row.Name, Snapshot: row.VersionID, Summary: row.Summary, Home: row.Home, Config: row.ConfigSnapshot, Soul: soul, SkillIDs: row.Skills}, nil
}

func (s Runs) CallActor(ctx context.Context, p domain.CallParent, historical bool) (domain.CallActor, error) {
	if !p.Valid() {
		return domain.CallActor{}, domain.ErrCallParentDenied
	}
	r, err := sqlc.New(s.Pool).AgentCallActor(ctx, sqlc.AgentCallActorParams{Historical: historical, App: p.App, Agent: p.Agent, Surface: p.Surface, Launch: p.ID, Tenant: p.Tenant, Root: p.Root, Actor: p.User, ActorRole: p.StoredRole()})
	if err != nil {
		return domain.CallActor{}, noRow(err, domain.ErrCallParentDenied)
	}
	return domain.CallActor{RootApp: r.RootApp, Entry: r.Entry, Linked: r.Linked, API: r.EnableApi, Site: r.EnableSite, Member: r.MemberRole, Maintainer: r.Maintainer, Creator: r.Creator}, nil
}
