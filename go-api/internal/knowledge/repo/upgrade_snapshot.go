package repo

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ReplayUpgrade(ctx context.Context, a domain.Scope, key string, models *domain.UpgradeModels) (*domain.UpgradeJob, error) {
	return knownUpgrade(ctx, sqlc.New(s.Pool), a, key, models, false)
}

func knownUpgrade(ctx context.Context, q *sqlc.Queries, a domain.Scope, key string, models *domain.UpgradeModels, includeActive bool) (*domain.UpgradeJob, error) {
	row, err := q.KnownUpgrade(ctx, sqlc.KnownUpgradeParams{Tenant: a.Tenant, Dataset: a.Dataset, OpKey: key, IncludeActive: includeActive})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row.Dataset != a.Dataset {
		return nil, domain.UpgradeConflict("Idempotency key belongs to another Dataset upgrade")
	}
	if models != nil && !models.Matches(jsonObject(row.ResolvedConfiguration)) {
		if row.Replay {
			return nil, domain.UpgradeConflict("Idempotency key belongs to another model selection")
		}
		return nil, domain.UpgradeConflict("Another Dataset upgrade is already in progress")
	}
	return readUpgrade(ctx, q, a, row.ID)
}

// The workspace lock serializes idempotency across datasets. Repeat both the
// dataset access check and replay lookup after acquiring the locks.
func (s *Store) SnapshotUpgrade(ctx context.Context, a domain.Scope, key string, models domain.UpgradeModels) (*domain.UpgradeJob, error) {
	var result *domain.UpgradeJob
	err := s.change(ctx, a, true, func(q *sqlc.Queries) error {
		existing, err := knownUpgrade(ctx, q, a, key, &models, true)
		if err != nil || existing != nil {
			result = existing
			return err
		}
		d, err := dataset(ctx, q, a)
		if err != nil {
			return err
		}
		if d.Provider == "external" {
			return domain.UpgradeConflict("External-provider Datasets cannot be upgraded")
		}
		scope, err := q.UpgradeScope(ctx, sqlc.UpgradeScopeParams{Tenant: a.Tenant, Dataset: a.Dataset, OwnerID: cmp.Or(d.Maintainer, d.CreatedBy)})
		if err != nil {
			return missing(err, domain.UpgradeConflict("Dataset maintainer is not an active account"))
		}
		docs, sources, err := upgradeDocuments(ctx, q, a, d.Name)
		if err != nil {
			return err
		}
		retrieval := upgradeObject(d.RetrievalModel)
		profile, err := models.Configuration(retrieval)
		if err != nil {
			return err
		}
		config, err := json.Marshal(object{"name": d.Name, "description": d.Description, "icon": domain.UpgradeIcon(jsonObject(d.IconInfo)),
			"indexing_technique": d.IndexingTechnique, "embedding_model": d.EmbeddingModel, "embedding_model_provider": d.EmbeddingModelProvider,
			"retrieval_model": retrieval, "summary_index_setting": upgradeObject(d.SummaryIndexSetting),
			"built_in_field_enabled": d.BuiltInFieldEnabled, "enable_api": d.EnableApi, "metadata_fields": json.RawMessage(scope.Fields)})
		if err != nil {
			return err
		}
		permissions, err := json.Marshal(object{"visibility": d.Permission, "member_account_ids": list(scope.Members)})
		if err != nil {
			return err
		}
		tags, err := json.Marshal(list(scope.Tags))
		if err != nil {
			return err
		}
		resolved, err := json.Marshal(profile)
		if err != nil {
			return err
		}
		id, err := q.CreateUpgrade(ctx, sqlc.CreateUpgradeParams{Tenant: a.Tenant, Dataset: a.Dataset, Actor: a.Account, OwnerID: scope.Owner, OpKey: key,
			Config: config, Permissions: permissions, Bindings: scope.Bindings, Tags: tags, Resolved: resolved, Documents: int32(len(docs)), Sources: int32(len(sources))})
		if err != nil {
			return err
		}
		if err = saveUpgradeInputs(ctx, q, a.Tenant, id, docs, sources); err != nil {
			return err
		}
		result, err = readUpgrade(ctx, q, a, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Decode arbitrary user metadata without rounding 64-bit numeric values.
func upgradeObject(raw []byte) object {
	var out object
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if !json.Valid(raw) || dec.Decode(&out) != nil || out == nil {
		return object{}
	}
	return out
}

func upgradeDocuments(ctx context.Context, q *sqlc.Queries, a domain.Scope, name string) ([]domain.UpgradeDocument, []domain.UpgradeSource, error) {
	rows, err := q.UpgradeOriginals(ctx, sqlc.UpgradeOriginalsParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if err != nil {
		return nil, nil, err
	}
	docs := make([]domain.UpgradeDocument, len(rows))
	for i, r := range rows {
		docs[i] = domain.UpgradeDocument{ID: r.ID, Name: r.Name, Kind: r.DataSourceType, Info: upgradeObject([]byte(r.Info)), Metadata: upgradeObject(r.DocMetadata),
			Indexing: r.IndexingStatus, Display: domain.DisplayStatus(r.IndexingStatus, r.Paused, r.Enabled, r.Archived), Enabled: r.Enabled, Archived: r.Archived}
	}
	sources, err := domain.GroupUpgradeSources(name, docs)
	return docs, sources, err
}

func saveUpgradeInputs(ctx context.Context, q *sqlc.Queries, tenant, job string, docs []domain.UpgradeDocument, sources []domain.UpgradeSource) error {
	for start := 0; start < len(docs); start += 200 {
		batch := docs[start:min(start+200, len(docs))]
		data, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		n, err := q.SnapshotUpgradeDocuments(ctx, sqlc.SnapshotUpgradeDocumentsParams{Tenant: tenant, Job: job, Docs: data})
		if err != nil {
			return err
		}
		if n != int64(len(batch)) {
			return domain.ErrProductOperation
		}
	}
	if len(sources) > 0 {
		data, err := json.Marshal(sources)
		if err != nil {
			return err
		}
		n, err := q.SnapshotUpgradeSources(ctx, sqlc.SnapshotUpgradeSourcesParams{Tenant: tenant, Job: job, Sources: data})
		if err != nil {
			return err
		}
		if n != int64(len(sources)) {
			return domain.ErrProductOperation
		}
	}
	return q.LeaseUpgradeFiles(ctx, sqlc.LeaseUpgradeFilesParams{Tenant: tenant, Job: job})
}
