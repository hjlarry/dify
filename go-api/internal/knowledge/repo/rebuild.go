package repo

import (
	"cmp"
	"context"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Change the route and schedule existing rows in the same transaction.
// Preserve manually edited segments and never reread or resplit the upload.
func (s *Store) rebuild(ctx context.Context, q *sqlc.Queries, a domain.Scope, old domain.Index, rebind bool) error {
	if rebind {
		current, err := s.index(ctx, q, a.Tenant, a.Dataset)
		if err != nil {
			return err
		}
		current.Backend = cmp.Or(old.Backend, current.Backend)
		// Only Qdrant multiplexes datasets in a collection bound to the new model.
		// All other backends need a fresh collection if dimensions can change.
		if current.Backend == "qdrant" {
			r, err := q.LegacySearchSettings(ctx, sqlc.LegacySearchSettingsParams{Tenant: a.Tenant, Dataset: a.Dataset, Whitelist: s.VectorWhitelist})
			if err != nil {
				return err
			}
			current.Collection = r.Collection
		} else {
			current.Collection = s.collectionName()
		}
		if err = setVectorRoute(ctx, q, current); err != nil {
			return err
		}
	}
	active, err := q.DatasetIndexSettingsChanged(ctx, sqlc.DatasetIndexSettingsChangedParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if err != nil {
		return err
	}
	batches := map[string]string{}
	for _, r := range active {
		batches[r.ID] = r.Batch
	}
	rows, err := q.DocumentCleanupScope(ctx, sqlc.DocumentCleanupScopeParams{Tenant: a.Tenant, Dataset: a.Dataset, Ids: []string{}})
	if err != nil {
		return err
	}
	for _, r := range rows {
		batch, live := batches[r.Document]
		if !live && len(r.Nodes) == 0 && len(r.Files) == 0 {
			continue
		}
		details := object{"settings": true, "rebuild": live, "batch": batch, "nodes": r.Nodes, "files": r.Files, "backend": old.Backend, "collection": old.Collection, "multimodal": old.Multimodal}
		if err = queue(ctx, q, a, r.Document, "refresh", details); err != nil {
			return err
		}
	}
	return nil
}
