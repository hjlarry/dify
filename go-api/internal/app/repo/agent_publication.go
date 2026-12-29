package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/spaceaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (e agentEditor) releaseSource(ctx context.Context) (domain.ReleaseSource, error) {
	var source domain.ReleaseSource
	if e.active.Scope != "roster" || e.active.Source != "agent_app" && e.active.Source != "imported" || e.sc.App == "" {
		return source, domain.ErrAgentMissing
	}
	source = domain.ReleaseSource{App: e.sc.App, Agent: e.sc.Agent, Version: e.active.VersionID}
	d, err := e.draft(ctx, "")
	switch {
	case err == nil:
		source.Draft, source.Home, source.Config = d.ID, d.Home, d.ConfigSnapshot
	case !errors.Is(err, pgx.ErrNoRows):
		return source, err
	case e.active.Config == "":
		return source, domain.ErrAgentVersion
	default:
		source.Home, source.Config = e.active.Home, e.active.Config
	}
	return source, nil
}

func (s *Store) PrepareAgentRelease(ctx context.Context, sc domain.Scope) (domain.ReleaseSource, error) {
	var out domain.ReleaseSource
	err := s.editAgent(ctx, sc, func(e agentEditor) error {
		var err error
		out, err = e.releaseSource(ctx)
		return err
	})
	return out, err
}

func publicationTargets(ctx context.Context, q *sqlc.Queries, tenant string, ids []string) map[string]domain.CallObservation {
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.PublicationTargets(ctx, sqlc.PublicationTargetsParams{Tenant: tenant, Targets: ids})
	if err != nil {
		return nil
	}
	obs := make(map[string]domain.CallObservation, len(ids))
	for _, id := range ids {
		obs[id] = domain.CallObservation{Reason: "deleted"}
	}
	for _, row := range rows {
		if row.Reason == "" {
			if _, err := domain.StoredComposer(row.Config); err != nil {
				row.Reason = "check_incomplete"
			}
		}
		obs[row.ID] = domain.CallObservation{Name: row.Name, Reason: row.Reason}
	}
	return obs
}

func (s *Store) PublishAgent(ctx context.Context, sc domain.Scope, expected domain.ReleaseSource, note *string) (domain.View, error) {
	var out domain.View
	err := s.editAgent(ctx, sc, func(e agentEditor) error {
		source, err := e.releaseSource(ctx)
		if err != nil {
			return err
		}
		if source != expected {
			return domain.ErrAgentChanged
		}
		c, err := domain.StoredComposer(source.Config)
		if err != nil {
			return err
		}
		targets := publicationTargets(ctx, e.q, sc.Tenant, c.CallTargets(sc.Agent))
		if findings := c.CallFindings(sc.Agent, targets); len(findings) > 0 {
			return &domain.CallReport{Source: sc.Agent, Name: e.active.Name, Maintainer: e.active.Creator, Findings: findings}
		}
		owner, err := e.q.LockAgentBuildOwner(ctx, sqlc.LockAgentBuildOwnerParams{Tenant: sc.Tenant, Agent: sc.Agent, App: e.sc.App})
		if err != nil {
			return missing(err, domain.ErrAgentMissing)
		}
		d, err := e.ensureDraft(ctx, "")
		if err != nil {
			return err
		}
		if err = e.checkResources(ctx, c); err != nil {
			return err
		}
		if err = spaceaccess.SyncApp(ctx, e.q, sc.Tenant, e.sc.App, sc.Account, "agent", c.Spaces); err != nil {
			return missing(err, domain.ErrUnavailableSpace)
		}
		if source.Home != "" {
			if _, err = e.q.AgentSessionHome(ctx, sqlc.AgentSessionHomeParams{Tenant: sc.Tenant, Agent: sc.Agent, Home: source.Home}); err != nil {
				return missing(err, domain.ComposerError("The Agent draft Home snapshot is unavailable."))
			}
		}
		config, err := json.Marshal(c.Soul)
		if err != nil {
			return err
		}
		out, err = e.publish(ctx, d, string(config), note, owner.Ready, owner.AppID)
		return err
	})
	return out, err
}

func requireAgentWrite(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrAgentChanged
	}
	return nil
}

func (e agentEditor) publish(ctx context.Context, d sqlc.EditorDraftRow, config string, note *string, ready bool, app string) (domain.View, error) {
	sc, q := e.sc, e.q
	if err := lockAddedAgentFiles(ctx, q, sc.Tenant, e.active.Config, config); err != nil {
		return nil, err
	}
	v, err := q.PublishAgentVersion(ctx, sqlc.PublishAgentVersionParams{Tenant: sc.Tenant, Agent: sc.Agent, Actor: sc.Account, Config: config, Home: d.Home, Note: note})
	if err != nil {
		return nil, err
	}
	if err = requireAgentWrite(q.RecordAgentPublication(ctx, sqlc.RecordAgentPublicationParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: v.ID})); err != nil {
		return nil, err
	}
	if err = q.SnapshotAgentSkills(ctx, sqlc.SnapshotAgentSkillsParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: v.ID, Actor: sc.Account}); err != nil {
		return nil, err
	}
	if err = requireAgentWrite(q.ActivateAgentPublication(ctx, sqlc.ActivateAgentPublicationParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: v.ID, Actor: sc.Account})); err != nil {
		return nil, err
	}
	next := d
	next.Base = v.ID
	d, err = e.save(ctx, "", sc.Account, d, next)
	if err != nil {
		return nil, err
	}
	kind := "update"
	if !ready {
		kind = "first"
		if app == "" {
			return nil, domain.ErrAgentMissing
		}
		if err = requireAgentWrite(q.EnablePublishedAgentApp(ctx, sqlc.EnablePublishedAgentAppParams{Tenant: sc.Tenant, App: app, Actor: sc.Account})); err != nil {
			return nil, err
		}
	}
	return domain.View{"result": "success", "publication_kind": kind, "active_config_snapshot_id": v.ID,
		"active_config_snapshot": json.RawMessage(v.Doc), "draft": json.RawMessage(d.Summary)}, nil
}
