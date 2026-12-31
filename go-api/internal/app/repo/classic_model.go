package repo

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ClassicRevision(ctx context.Context, sc domain.Scope) (domain.ClassicRevision, error) {
	row, err := sqlc.New(s.Pool).ClassicRevision(ctx, sqlc.ClassicRevisionParams{Tenant: sc.Tenant, App: sc.App})
	if err != nil {
		return domain.ClassicRevision{}, missing(err, domain.ErrConsoleApp)
	}
	cur := domain.ClassicRevision{Mode: row.Mode, ID: row.ConfigID}
	if row.AgentMode != "" && json.Unmarshal([]byte(row.AgentMode), &cur.Agent) != nil {
		return cur, domain.Invalid("Invalid saved Agent settings.")
	}
	if row.Mode == "agent-chat" && row.ConfigID == "" {
		return cur, domain.Invalid("Original app model config not found")
	}
	return cur, nil
}

// Provider I/O happens before the transaction. Pin the exact revision that
// supplied the masked parameters, then update the application and dataset
// references together. A second editor must not silently undo a rotation.
func (s *Store) SaveClassicRevision(ctx context.Context, sc domain.Scope, base domain.ClassicRevision, next domain.ClassicModel) error {
	ids, required := next.DatasetReferences(base.Mode)
	return s.withApp(ctx, sc, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if app.Status != "normal" || app.Mode != "agent-chat" && app.Mode != "chat" {
			return domain.ErrConsoleApp
		}
		if app.ConfigID != base.ID || app.Mode != base.Mode {
			return identity.Reject(409, "conflict", "Model configuration has changed. Reload and try again.")
		}
		allowed, err := q.LockClassicDatasets(ctx, sqlc.LockClassicDatasetsParams{Tenant: sc.Tenant, Ids: ids})
		if err != nil {
			return err
		}
		for _, id := range required {
			if !slices.Contains(allowed, id) {
				return domain.Invalid("Dataset ID does not exist, please check your permission.")
			}
		}
		if base.PromotesAgent() {
			n, err := q.PromoteClassicAgent(ctx, sqlc.PromoteClassicAgentParams{Tenant: sc.Tenant, App: sc.App})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrConsoleApp
			}
		}
		if err = linkModel(ctx, q, sc, next.StorageFields()); err != nil {
			return err
		}
		return q.SyncClassicDatasets(ctx, sqlc.SyncClassicDatasetsParams{Tenant: sc.Tenant, App: sc.App, Ids: allowed})
	})
}

// ConvertChat locks the source revision but never writes a draft against it.
// A failed icon check or draft save rolls back the new app and its site as well.
func (s *Store) ConvertChat(ctx context.Context, sc domain.Scope, options domain.ChatConversion) (domain.ConvertedChat, error) {
	var out domain.ConvertedChat
	err := s.withApp(ctx, sc, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if app.Mode != "chat" || app.Status != "normal" {
			return domain.ErrConsoleApp
		}
		row, err := q.ClassicConversionSource(ctx, sqlc.ClassicConversionSourceParams{Tenant: sc.Tenant, App: sc.App})
		if err != nil {
			return missing(err, domain.Invalid("App model config is required"))
		}
		meta := options.Metadata(domain.Metadata{Name: app.Name, IconType: row.IconType, Icon: row.Icon, IconBackground: row.IconBackground})
		if err = meta.Validate(true); err != nil {
			return err
		}
		cfg, err := modelConfig(row.ModelConfig, true)
		if err != nil {
			return err
		}
		draft, err := domain.ClassicModel(cfg).ChatflowDraft()
		if err != nil {
			return err
		}
		id, err := create(ctx, q, sc, meta, nil)
		if err != nil {
			return err
		}
		flags, err := q.InheritChatflowSettings(ctx, sqlc.InheritChatflowSettingsParams{Tenant: sc.Tenant, Origin: sc.App, Target: id})
		if err != nil {
			return err
		}
		target := domain.Scope{Tenant: sc.Tenant, Account: sc.Account, App: id}
		if _, err = s.save(ctx, q, target, meta.Mode, sqlc.Workflow{}, *draft); err != nil {
			return err
		}
		out = domain.ConvertedChat{ID: id, APIEnabled: flags.ApiEnabled, SiteEnabled: flags.SiteEnabled}
		return nil
	})
	if err != nil {
		return domain.ConvertedChat{}, err
	}
	s.created(ctx, sc.Tenant, out.ID, "advanced-chat")
	return out, nil
}

// ConvertLegacyAgents is an explicit operator migration. The public site
// read path only upgrades its own app and has different selection rules.
func (s *Store) ConvertLegacyAgents(ctx context.Context) (apps, conversations int64, err error) {
	q := sqlc.New(s.Pool)
	for {
		batch, err := q.ConvertLegacyAgentBatch(ctx)
		if err != nil || batch.Apps == 0 {
			return apps, conversations, err
		}
		apps += batch.Apps
		conversations += batch.Conversations
	}
}
