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
		// A failed read becomes a retryable finding for each requested target.
		targets, _ := callObservations(ctx, e.q, sc.Tenant, c.CallTargets(sc.Agent), false)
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

type versionWrite struct {
	Previous, Before, Config, Home, Operation string
	Note                                      *string
	HasModel, WithSummary                     bool
}

// Snapshot data and revision history are immutable. Even a save to the
// current visible version allocates a distinct snapshot for pinned runs.
func (e agentEditor) writeVersion(ctx context.Context, in versionWrite) (sqlc.CreateComposerVersionRow, error) {
	sc, q := e.sc, e.q
	var v sqlc.CreateComposerVersionRow
	if err := lockAddedAgentFiles(ctx, q, sc.Tenant, in.Before, in.Config); err != nil {
		return v, err
	}
	v, err := q.CreateComposerVersion(ctx, sqlc.CreateComposerVersionParams{Tenant: sc.Tenant, Agent: sc.Agent, Actor: sc.Account,
		Config: in.Config, Home: in.Home, Note: in.Note, WithSummary: in.WithSummary})
	if err != nil {
		return v, err
	}
	if err = requireAgentWrite(q.RecordAgentPublication(ctx, sqlc.RecordAgentPublicationParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: v.ID, Previous: in.Previous, Operation: in.Operation})); err != nil {
		return v, err
	}
	err = requireAgentWrite(q.ActivateAgentPublication(ctx, sqlc.ActivateAgentPublicationParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: v.ID, Actor: sc.Account, HasModel: in.HasModel}))
	return v, err
}

func (e agentEditor) publish(ctx context.Context, d sqlc.EditorDraftRow, config string, note *string, ready bool, app string) (domain.View, error) {
	sc, q := e.sc, e.q
	v, err := e.writeVersion(ctx, versionWrite{Previous: e.active.VersionID, Before: e.active.Config, Config: config, Home: d.Home,
		Operation: "publish_draft", Note: note, HasModel: true, WithSummary: true})
	if err != nil {
		return nil, err
	}
	if err = q.SnapshotAgentSkills(ctx, sqlc.SnapshotAgentSkillsParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: v.ID, Actor: sc.Account}); err != nil {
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
