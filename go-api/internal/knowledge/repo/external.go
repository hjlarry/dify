package repo

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Templates(ctx context.Context, tenant, id string, f domain.FilterPage) (domain.Page, error) {
	q := sqlc.New(s.Pool)
	rows, err := q.ExternalTemplates(ctx, sqlc.ExternalTemplatesParams{Tenant: tenant, Template: id, Keyword: f.Keyword, StartAt: f.Offset(), PageSize: int32(f.Limit)})
	if err != nil {
		return domain.Page{}, err
	}
	total := int64(len(rows))
	if id == "" {
		total, err = q.CountExternalTemplates(ctx, sqlc.CountExternalTemplatesParams{Tenant: tenant, Keyword: f.Keyword})
		if err != nil {
			return domain.Page{}, err
		}
	} else if len(rows) == 0 {
		return domain.Page{}, domain.ErrTemplate
	}
	items := make([]object, 0, len(rows))
	for _, r := range rows {
		var key any
		if r.Authenticated {
			key = domain.HiddenKey
		}
		var bindings []object
		if err = json.Unmarshal(r.Bindings, &bindings); err != nil {
			return domain.Page{}, err
		}
		items = append(items, object{"id": r.ID, "tenant_id": tenant, "name": r.Name, "description": r.Description,
			"settings": object{"endpoint": r.Endpoint, "api_key": key}, "dataset_bindings": bindings,
			"created_by": r.CreatedBy, "created_at": r.CreatedAt.Time.Format("2006-01-02T15:04:05.999999")})
	}
	return f.Result(total, items), nil
}

func (s *Store) TemplateSettings(ctx context.Context, tenant, id string) (domain.ExternalSettings, error) {
	var settings domain.ExternalSettings
	text, err := sqlc.New(s.Pool).ExternalSettings(ctx, sqlc.ExternalSettingsParams{Tenant: tenant, Template: id})
	if err != nil {
		return settings, missing(err, domain.ErrTemplate)
	}
	err = json.Unmarshal([]byte(text), &settings)
	return settings, err
}

func (s *Store) SaveTemplate(ctx context.Context, a domain.Scope, id, name string, settings domain.ExternalSettings, expected string) (string, error) {
	encoded, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	q := sqlc.New(s.Pool)
	if id == "" {
		id = uuid.NewString()
		return id, q.CreateExternalTemplate(ctx, sqlc.CreateExternalTemplateParams{Template: id, Tenant: a.Tenant, Account: a.Account, Name: name, Settings: string(encoded)})
	}
	n, err := q.UpdateExternalTemplate(ctx, sqlc.UpdateExternalTemplateParams{Tenant: a.Tenant, Account: a.Account, Template: id, Name: name, Settings: string(encoded), Expected: expected})
	if err == nil && n == 0 {
		if expected != "" {
			return "", domain.ErrKeyChanged
		}
		return "", domain.ErrTemplate
	}
	return id, err
}

func (s *Store) DeleteTemplate(ctx context.Context, tenant, id string) error {
	n, err := sqlc.New(s.Pool).DeleteExternalTemplate(ctx, sqlc.DeleteExternalTemplateParams{Tenant: tenant, Template: id})
	if err == nil && n == 0 {
		return domain.ErrTemplate
	}
	return err
}

func (s *Store) ExternalTarget(ctx context.Context, tenant, dataset string) (domain.ExternalRequest, error) {
	var target domain.ExternalRequest
	row, err := sqlc.New(s.Pool).ExternalTarget(ctx, sqlc.ExternalTargetParams{Tenant: tenant, Dataset: dataset})
	if err != nil {
		return target, missing(err, domain.ErrTemplate)
	}
	if err = json.Unmarshal([]byte(row.Settings), &target.Settings); err != nil {
		return target, domain.ErrRetrieval
	}
	target.KnowledgeID = row.ExternalKnowledgeID
	target.Retrieval = jsonObject(row.RetrievalModel)
	if len(target.Retrieval) == 0 {
		target.Retrieval = object{"top_k": 2, "score_threshold": 0.0}
	}
	return target, nil
}

func (s *Store) RecordQuery(ctx context.Context, a domain.Scope, content string) error {
	n, err := sqlc.New(s.Pool).AddDatasetQuery(ctx, sqlc.AddDatasetQueryParams{Tenant: a.Tenant, Dataset: a.Dataset, Content: content, Actor: a.Account, Role: "account", Source: "hit_testing"})
	if err == nil && n == 0 {
		return domain.ErrMissing
	}
	return err
}
