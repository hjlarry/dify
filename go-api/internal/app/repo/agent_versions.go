package repo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Store) AgentVersions(ctx context.Context, sc domain.Scope, version string) (domain.View, error) {
	q := sqlc.New(s.Pool)
	if _, err := q.AgentVersionOwner(ctx, sqlc.AgentVersionOwnerParams{Tenant: sc.Tenant, Agent: sc.Agent}); err != nil {
		return nil, missing(err, domain.ErrAgentMissing)
	}
	rows, err := q.VisibleAgentVersions(ctx, sqlc.VisibleAgentVersionsParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: version})
	if err != nil {
		return nil, err
	}
	if version == "" {
		data := make([]json.RawMessage, 0, len(rows))
		for _, row := range rows {
			data = append(data, json.RawMessage(row.Summary))
		}
		return domain.View{"data": data}, nil
	}
	if len(rows) != 1 {
		return nil, domain.ErrAgentVersion
	}
	var doc domain.View
	if err = json.Unmarshal([]byte(rows[0].Summary), &doc); err != nil {
		return nil, err
	}
	config, err := domain.StoredComposer(rows[0].Config)
	if err != nil {
		return nil, err
	}
	history, err := q.AgentVersionHistory(ctx, sqlc.AgentVersionHistoryParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: version})
	if err != nil {
		return nil, err
	}
	doc["config_snapshot"], doc["revisions"] = config.Soul, json.RawMessage(history)
	return doc, nil
}

// Restore only replaces the shared draft. The active snapshot, existing
// sessions and all personal Build drafts keep their original generations.
func (s *Store) RestoreAgentVersion(ctx context.Context, sc domain.Scope, version string) (domain.View, error) {
	var out domain.View
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		active, err := q.AgentVersionOwner(ctx, sqlc.AgentVersionOwnerParams{Tenant: sc.Tenant, Agent: sc.Agent})
		if err != nil {
			return missing(err, domain.ErrAgentMissing)
		}
		rows, err := q.VisibleAgentVersions(ctx, sqlc.VisibleAgentVersionsParams{Tenant: sc.Tenant, Agent: sc.Agent, VersionID: version})
		if err != nil {
			return err
		}
		if len(rows) != 1 || version == "" {
			return domain.ErrAgentVersion
		}
		selected := rows[0]
		e := agentEditor{q: q, sc: sc}
		prev, err := e.draft(ctx, "")
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		config, err := domain.StoredComposer(selected.Config)
		if err != nil {
			return err
		}
		payload, err := json.Marshal(config.Soul)
		if err != nil {
			return err
		}
		next, err := e.save(ctx, "", sc.Account, prev, sqlc.EditorDraftRow{ConfigSnapshot: string(payload), Base: selected.ID, Home: selected.Home})
		if err != nil {
			return err
		}
		if err = q.MarkAgentRestore(ctx, sqlc.MarkAgentRestoreParams{Tenant: sc.Tenant, Agent: sc.Agent, Account: sc.Account, VersionID: version}); err != nil {
			return err
		}
		managed := len(config.Config.Calls) > 0 || config.Config.Temporary
		mentions, _ := run.PromptMentions(config.Config.Prompt.System)
		for _, m := range mentions {
			if m.Kind == "agent" {
				managed = true
				break
			}
		}
		if _, err = advanceComposer(ctx, q, sc.Tenant, "agent:"+sc.Agent, managed); err != nil {
			return err
		}
		out = domain.View{"result": "success", "active_config_snapshot_id": cmp.Or(active, version), "draft_config_id": next.ID, "restored_version_id": version}
		return nil
	})
	return out, err
}
