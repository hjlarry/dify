package repo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) CopyAgent(ctx context.Context, sc domain.Scope, overrides domain.AgentCopy) (domain.Scope, error) {
	target := domain.Scope{Tenant: sc.Tenant, Account: sc.Account}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		src, err := q.AgentCopyOrigin(ctx, sqlc.AgentCopyOriginParams{Tenant: sc.Tenant, Agent: sc.Agent})
		if err != nil {
			return missing(err, domain.ErrAgentMissing)
		}
		if src.Version == "" {
			return domain.ErrAgentVersion
		}
		meta, err := overrides.Resolve(src.Metadata)
		if err != nil {
			return err
		}
		if overrides.Name == "" {
			candidates := domain.AgentCopyNames(meta.Name, time.Now().Unix())
			meta.Name, err = freeRosterName(ctx, q, sc.Tenant, candidates)
			if err != nil {
				return err
			}
		}
		snapshot, err := domain.StoredComposer(src.Config)
		if err != nil {
			return err
		}
		if err = createRosterAgent(ctx, q, &target, meta, &snapshot); err != nil {
			return err
		}
		if err = requireAgentWrite(q.CopyRosterSettings(ctx, sqlc.CopyRosterSettingsParams{Tenant: sc.Tenant, TargetApp: target.App, SourceApp: src.App, Original: src.Version})); err != nil {
			return err
		}
		version := src.Version
		if !src.ActiveConfigIsPublished {
			version = ""
		}
		return copyAgentSkills(ctx, q, sc, sc.Agent, version, target.Agent, "")
	})
	if err != nil {
		return domain.Scope{}, err
	}
	s.created(ctx, target.Tenant, target.App, "agent")
	return target, nil
}
