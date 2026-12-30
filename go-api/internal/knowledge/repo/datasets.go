package repo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) collectionName() string {
	return cmp.Or(s.VectorPrefix, "Vector_index") + "_" + strings.ReplaceAll(uuid.NewString(), "-", "_") + "_Node"
}

func (s *Store) linkCollection(ctx context.Context, q *sqlc.Queries, a domain.Scope, provider, model string) error {
	if err := q.LockKnowledgeCollection(ctx, "knowledge:collection:"+provider+":"+model); err != nil {
		return err
	}
	id, err := q.KnowledgeCollection(ctx, sqlc.KnowledgeCollectionParams{Provider: provider, Model: model})
	if errors.Is(err, pgx.ErrNoRows) {
		name := s.collectionName()
		id, err = q.InsertKnowledgeCollection(ctx, sqlc.InsertKnowledgeCollectionParams{Provider: provider, Model: model, Collection: name})
	}
	if err != nil {
		return err
	}
	return q.LinkKnowledgeCollection(ctx, sqlc.LinkKnowledgeCollectionParams{Tenant: a.Tenant, Dataset: a.Dataset, Binding: id})
}

func bindExternal(ctx context.Context, q *sqlc.Queries, a domain.Scope, d domain.DatasetChange, previous object) error {
	api := cmp.Or(d.ExternalAPI, domain.Text(previous["external_knowledge_api_id"]))
	id := cmp.Or(d.ExternalID, domain.Text(previous["external_knowledge_id"]))
	if api == "" || id == "" {
		return domain.Invalid("External knowledge ID and API ID are required.")
	}
	if err := q.UnbindExternalDataset(ctx, sqlc.UnbindExternalDatasetParams{Tenant: a.Tenant, Dataset: a.Dataset}); err != nil {
		return err
	}
	n, err := q.BindExternalDataset(ctx, sqlc.BindExternalDatasetParams{Tenant: a.Tenant, Dataset: a.Dataset, Account: a.Account, Binding: uuid.NewString(), Api: api, ExternalID: id})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.Invalid("External API template not found.")
	}
	return nil
}

func saveMembers(ctx context.Context, q *sqlc.Queries, a domain.Scope, ids []string) error {
	if ids == nil {
		return nil
	}
	if err := q.ClearDatasetMembers(ctx, sqlc.ClearDatasetMembersParams{Tenant: a.Tenant, Dataset: a.Dataset}); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	n, err := q.AddDatasetMembers(ctx, sqlc.AddDatasetMembersParams{Tenant: a.Tenant, Dataset: a.Dataset, Members: ids})
	if err != nil {
		return err
	}
	if n != int64(len(ids)) {
		return domain.Invalid("Unknown workspace member.")
	}
	return nil
}

func (s *Store) SaveDataset(ctx context.Context, a domain.Scope, d domain.DatasetChange) (string, error) {
	creating := a.Dataset == ""
	err := s.change(ctx, a, creating || d.Name != nil, func(q *sqlc.Queries) error {
		var current sqlc.DatasetViewsRow
		if !creating {
			var err error
			current, err = dataset(ctx, q, a)
			if err != nil {
				return err
			}
			d.Provider = current.Provider
		}
		members, err := d.MemberIDs(a, current.Permission, current.Members)
		if err != nil {
			return err
		}
		if d.Name != nil {
			taken, err := q.DatasetNameTaken(ctx, sqlc.DatasetNameTakenParams{Tenant: a.Tenant, Name: *d.Name, ExcludeID: a.Dataset})
			if err != nil {
				return err
			}
			if taken {
				return domain.ErrDuplicate
			}
		}
		if d.Icon["icon_type"] == "image" {
			ok, err := q.DatasetIconExists(ctx, sqlc.DatasetIconExistsParams{Tenant: a.Tenant, FileID: domain.Text(d.Icon["icon"])})
			if err != nil {
				return err
			}
			if !ok {
				return domain.Invalid("Icon file not found.")
			}
		}
		if d.Provider == "external" && d.ExternalRetrieval != nil {
			d.Retrieval = d.ExternalRetrieval
		}
		technique := cmp.Or(d.Technique, value(current.IndexingTechnique))
		if technique != "high_quality" {
			d.Model, d.ModelProvider = "", ""
		}
		model, provider := cmp.Or(d.Model, value(current.EmbeddingModel)), cmp.Or(d.ModelProvider, value(current.EmbeddingModelProvider))
		if technique == "high_quality" && (model == "" || provider == "" || !creating && value(current.IndexingTechnique) != "high_quality" && d.Model == "") {
			return domain.Invalid("Embedding model provider and model are required for high quality indexing")
		}
		config, err := json.Marshal(d)
		if err != nil {
			return err
		}
		var previous domain.Index
		rebind := !creating && d.Provider != "external" && (technique != value(current.IndexingTechnique) || technique == "high_quality" && (model != value(current.EmbeddingModel) || provider != value(current.EmbeddingModelProvider)))
		rebuild := rebind || !creating && technique == "high_quality" && d.Provider != "external" && d.Multimodal != nil && *d.Multimodal != current.IsMultimodal
		if rebuild {
			previous, err = s.index(ctx, q, a.Tenant, a.Dataset)
			if err != nil {
				return err
			}
		}
		if creating {
			a.Dataset, err = q.InsertDataset(ctx, sqlc.InsertDatasetParams{Tenant: a.Tenant, Account: a.Account, Config: config})
		} else {
			err = q.PatchDataset(ctx, sqlc.PatchDatasetParams{Tenant: a.Tenant, Account: a.Account, Dataset: a.Dataset, Config: config, Rebind: rebind})
		}
		if err != nil {
			return err
		}
		if d.Provider == "external" && (creating || d.ExternalID != "" || d.ExternalAPI != "") {
			if err = bindExternal(ctx, q, a, d, jsonObject(current.External)); err != nil {
				return err
			}
		}
		if technique == "high_quality" && d.Provider != "external" && (creating || rebind) {
			if err = s.linkCollection(ctx, q, a, provider, model); err != nil {
				return err
			}
		}
		if rebuild {
			if err = s.rebuild(ctx, q, a, previous, rebind && technique == "high_quality"); err != nil {
				return err
			}
		}
		return saveMembers(ctx, q, a, members)
	})
	if err != nil {
		return "", err
	}
	return a.Dataset, nil
}

func (s *Store) RemoveDataset(ctx context.Context, a domain.Scope) error {
	return s.change(ctx, a, true, func(q *sqlc.Queries) error {
		d, err := dataset(ctx, q, a)
		if err != nil {
			return err
		}
		if d.AppCount > 0 {
			return domain.ErrInUse
		}
		return s.removeDataset(ctx, q, a)
	})
}

func (s *Store) WorkspaceDatasetIDs(ctx context.Context, tenant string) ([]string, error) {
	return sqlc.New(s.Pool).WorkspaceDatasetIDs(ctx, tenant)
}

// RemoveWorkspaceDataset runs only as part of authenticated tenant-wide
// cleanup. The app deletion worker may not have removed its joins yet.
func (s *Store) RemoveWorkspaceDataset(ctx context.Context, tenant, id string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockCleanupWorkspace(ctx, tenant); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		_, err := q.LockKnowledgeDataset(ctx, sqlc.LockKnowledgeDatasetParams{Tenant: tenant, Dataset: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.removeDataset(ctx, q, domain.Scope{Tenant: tenant, Dataset: id})
	})
}

func (s *Store) removeDataset(ctx context.Context, q *sqlc.Queries, a domain.Scope) error {
	if err := q.RevokeLastDatasetKeys(ctx, sqlc.RevokeLastDatasetKeysParams{Tenant: a.Tenant, Dataset: a.Dataset}); err != nil {
		return err
	}
	if err := s.queueRemoval(ctx, q, a, nil); err != nil {
		return err
	}
	kw, e := q.LegacyKeywordIndex(ctx, sqlc.LegacyKeywordIndexParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return e
	}
	if e == nil && kw.DataSourceType != "database" {
		if err := queue(ctx, q, a, "", "files", object{"keyword": true}); err != nil {
			return err
		}
	}
	n, err := q.RemoveDataset(ctx, sqlc.RemoveDatasetParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if err == nil && n != 1 {
		return domain.ErrMissing
	}
	return err
}
