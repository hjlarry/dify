package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type ProviderMigration struct {
	Candidates, Changed, Invalid int
	FirstInvalid                 string
}

type providerUpdate struct {
	ID        string `json:"id"`
	Original  string `json:"original"`
	Canonical string `json:"canonical"`
	Rerank    string `json:"rerank,omitempty"`
}

func providerChange(row sqlc.LegacyProviderPageRow, tool bool) (providerUpdate, bool) {
	parse := domain.ModelID
	if tool {
		parse = domain.ToolID
	}
	id, err := parse(row.Original)
	if err != nil || len(id.String()) > 255 {
		return providerUpdate{}, false
	}
	p := providerUpdate{ID: row.ID, Original: row.Original, Canonical: id.String()}
	if row.Rerank != "" && !strings.Contains(row.Rerank, "/") {
		rerank, err := domain.ModelID(row.Rerank)
		if err != nil {
			return providerUpdate{}, false
		}
		p.Rerank = rerank.String()
	}
	return p, true
}

// Each transaction sees one stable page. In particular, a concurrent change
// to a dataset's retrieval model aborts the page instead of being lost.
func (s *Store) MigrateProviderIDs(ctx context.Context, dry bool) (ProviderMigration, error) {
	var result ProviderMigration
	tables := []struct {
		name   string
		update func(*sqlc.Queries, context.Context, []byte) (int64, error)
	}{
		{"providers", (*sqlc.Queries).MigrateProvidersIDs},
		{"provider_models", (*sqlc.Queries).MigrateProviderModelsIDs},
		{"provider_orders", (*sqlc.Queries).MigrateProviderOrdersIDs},
		{"tenant_default_models", (*sqlc.Queries).MigrateTenantDefaultModelsIDs},
		{"tenant_preferred_model_providers", (*sqlc.Queries).MigrateTenantPreferredModelProvidersIDs},
		{"provider_model_settings", (*sqlc.Queries).MigrateProviderModelSettingsIDs},
		{"datasets", (*sqlc.Queries).MigrateDatasetsIDs},
		{"embeddings", (*sqlc.Queries).MigrateEmbeddingsIDs},
		{"dataset_collection_bindings", (*sqlc.Queries).MigrateDatasetCollectionBindingsIDs},
		{"tool_builtin_providers", (*sqlc.Queries).MigrateToolBuiltinProvidersIDs},
	}
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead}
	if dry {
		opts.AccessMode = pgx.ReadOnly
	}
	for _, table := range tables {
		args := sqlc.LegacyProviderPageParams{Source: table.name, AfterID: uuid.Nil.String(), Batch: 5000}
		if table.name == "datasets" {
			args.Batch = 1000
		}
		for {
			var page []sqlc.LegacyProviderPageRow
			var updates []providerUpdate
			err := pgx.BeginTxFunc(ctx, s.Pool, opts, func(tx pgx.Tx) error {
				q := sqlc.New(tx)
				var err error
				page, err = q.LegacyProviderPage(ctx, args)
				if err != nil {
					return err
				}
				for _, row := range page {
					change, ok := providerChange(row, table.name == "tool_builtin_providers")
					if !ok {
						result.Invalid++
						if result.FirstInvalid == "" {
							result.FirstInvalid = table.name + "/" + row.ID
						}
						continue
					}
					updates = append(updates, change)
				}
				if dry || len(updates) == 0 {
					return nil
				}
				raw, err := json.Marshal(updates)
				if err != nil {
					return err
				}
				n, err := table.update(q, ctx, raw)
				if err != nil {
					return err
				}
				if n != int64(len(updates)) {
					return errors.New("provider migration row count changed")
				}
				return nil
			})
			if err != nil {
				return result, fmt.Errorf("migrate %s: %w", table.name, err)
			}
			result.Candidates += len(page)
			result.Changed += len(updates)
			if len(page) < int(args.Batch) {
				break
			}
			args.AfterID = page[len(page)-1].ID
		}
	}
	return result, nil
}
