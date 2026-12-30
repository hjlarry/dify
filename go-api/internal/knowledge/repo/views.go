package repo

import (
	"context"
	"encoding/json"
	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type object = domain.Object

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func value[T any](p *T) (z T) {
	if p != nil {
		return *p
	}
	return z
}
func jsonObject(data []byte) object {
	var v object
	if json.Unmarshal(data, &v) != nil || v == nil {
		return object{}
	}
	return v
}
func list[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func datasetPage(ctx context.Context, q *sqlc.Queries, a domain.Scope, filter domain.DatasetFilter) (sqlc.DatasetPageRow, error) {
	return q.DatasetPage(ctx, sqlc.DatasetPageParams{Tenant: a.Tenant, Account: a.Account, ActorRole: a.Role, Service: a.Service(), Restricted: a.Resource,
		Rbac: a.RBAC, Preview: a.Preview, IncludeOwn: a.IncludeOwn, Grants: list(a.Grants), Keyword: filter.Keyword, Ids: list(filter.IDs), Tags: list(filter.Tags), Creators: list(filter.Creators),
		IncludeAll: filter.All, PageSize: int32(filter.Limit), StartAt: filter.Offset()})
}

func (s *Store) Datasets(ctx context.Context, a domain.Scope, filter domain.DatasetFilter) (domain.Page, error) {
	var page domain.Page
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		p, err := datasetPage(ctx, q, a, filter)
		if err != nil {
			return err
		}
		rows, err := q.DatasetViews(ctx, sqlc.DatasetViewsParams{Tenant: a.Tenant, Ids: p.Results})
		if err != nil {
			return err
		}
		data := make([]object, 0, len(rows))
		for _, row := range rows {
			data = append(data, view(a, row, true))
		}
		if !a.Service() && len(rows) > 0 {
			latest, err := latestUpgrades(ctx, q, a.Tenant, p.Results)
			if err != nil {
				return err
			}
			for i, row := range rows {
				data[i]["knowledge_fs_upgrade"] = domain.DiscoverUpgrade(latest[row.ID], filter.UpgradesEnabled, row.Provider)
			}
		}
		page = filter.Result(p.Total, data)
		return nil
	})
	return page, err
}

func dataset(ctx context.Context, q *sqlc.Queries, a domain.Scope) (sqlc.DatasetViewsRow, error) {
	rows, err := q.DatasetViews(ctx, sqlc.DatasetViewsParams{Tenant: a.Tenant, Ids: []string{a.Dataset}})
	if err != nil {
		return sqlc.DatasetViewsRow{}, err
	}
	if len(rows) != 1 {
		return sqlc.DatasetViewsRow{}, domain.ErrMissing
	}
	r := rows[0]
	return r, a.Check(r.Permission, r.Maintainer, slices.Contains(r.Members, a.Account), r.EnableApi)
}

func (s *Store) Dataset(ctx context.Context, a domain.Scope) (object, error) {
	row, err := dataset(ctx, sqlc.New(s.Pool), a)
	if err != nil {
		return nil, err
	}
	return view(a, row, false), nil
}

func view(a domain.Scope, r sqlc.DatasetViewsRow, listing bool) object {
	technique := value(r.IndexingTechnique)
	retrieval := jsonObject(r.RetrievalModel)
	model := domain.RetrievalView(retrieval, !listing && technique == "economy")
	ext := domain.Project(retrieval, object{"top_k": model["top_k"], "score_threshold": nil, "score_threshold_enabled": nil})
	if len(retrieval) == 0 {
		ext["score_threshold"] = 0.0
	}
	var metadata []object
	if json.Unmarshal(r.Metadata, &metadata) != nil {
		metadata = []object{}
	}
	if r.BuiltInFieldEnabled {
		metadata = append(metadata, domain.BuiltinMetadata()...)
	}
	var embedding any = nullable(value(r.EmbeddingModelProvider))
	if technique == "high_quality" && value(r.EmbeddingModelProvider) != "" {
		if id, err := provider.ParseID(*r.EmbeddingModelProvider); err == nil {
			embedding = id.String()
		}
	}
	out := object{
		"id": r.ID, "name": r.Name, "description": r.Description, "provider": r.Provider, "permission": r.Permission,
		"data_source_type": nullable(value(r.DataSourceType)), "indexing_technique": nullable(technique),
		"app_count": r.AppCount, "document_count": r.DocumentCount, "word_count": r.WordCount,
		"created_by": r.CreatedBy, "author_name": r.AuthorName, "created_at": r.CreatedAt.Time.Unix(), "updated_by": nullable(r.UpdatedBy), "updated_at": r.UpdatedAt.Time.Unix(),
		"embedding_model": nullable(value(r.EmbeddingModel)), "embedding_model_provider": embedding, "retrieval_model_dict": model,
		"summary_index_setting": domain.Project(jsonObject(r.SummaryIndexSetting), object{"enable": nil, "model_name": nil, "model_provider_name": nil, "summary_prompt": nil}),
		"tags":                  json.RawMessage(r.Tags), "doc_form": nullable(r.DocForm), "external_retrieval_model": ext,
		"external_knowledge_info": domain.Project(jsonObject(r.External), object{"external_knowledge_id": nil, "external_knowledge_api_id": nil, "external_knowledge_api_name": nil, "external_knowledge_api_endpoint": nil}),
		"doc_metadata":            metadata, "built_in_field_enabled": r.BuiltInFieldEnabled, "pipeline_id": nullable(r.PipelineID),
		"runtime_mode": r.RuntimeMode, "chunk_structure": r.ChunkStructure, "is_published": false,
		"icon_info":       domain.Project(jsonObject(r.IconInfo), object{"icon_type": nil, "icon": nil, "icon_background": nil, "icon_url": nil}),
		"total_documents": r.DocumentCount, "total_available_documents": r.Available, "enable_api": r.EnableApi, "is_multimodal": r.IsMultimodal, "maintainer": nullable(r.Maintainer),
	}
	if !a.Service() {
		out["permission_keys"] = list(a.Permissions.For(r.ID))
		out["keyword_number"] = r.KeywordNumber
		if listing {
			out["partial_member_list"] = []string{}
		} else {
			out["partial_member_list"] = nil
		}
	}
	if (!listing || !a.Service()) && r.Permission == "partial_members" {
		out["partial_member_list"] = r.Members
	}
	return out
}

func (s *Store) GrantedTags(ctx context.Context, a domain.Scope) ([]app.Tag, error) {
	grants := a.Grants
	if a.Dataset != "" {
		grants = []string{a.Dataset}
	}
	rows, err := sqlc.New(s.Pool).GrantedKnowledgeTags(ctx, sqlc.GrantedKnowledgeTagsParams{Tenant: a.Tenant, Grants: grants})
	if err != nil {
		return nil, err
	}
	out := make([]app.Tag, 0, len(rows))
	for _, r := range rows {
		out = append(out, app.Tag{ID: r.ID, Name: r.Name, Count: r.BindingCount, Type: "knowledge"})
	}
	return out, nil
}
