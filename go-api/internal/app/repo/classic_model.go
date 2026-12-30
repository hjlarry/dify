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
