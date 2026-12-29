package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) importLimits(ctx context.Context, a domain.Scope, d *domain.DocumentWrite) error {
	if !s.Auth.Config.BillingEnabled {
		return nil
	}
	sub, err := s.Auth.SaaS.Subscription(ctx, a.Tenant, false)
	if err != nil {
		return err
	}
	if !sub.BillingEnabled {
		return nil
	}
	if vector := sub.Quotas["vector_space"]; vector.Limit > 0 && vector.Size >= float64(vector.Limit) {
		return domain.Invalid("You have reached the vector space limit of your subscription.")
	}
	if d.Original != "" {
		return nil
	}
	count := len(d.Sources)
	if count > 1 && sub.Plan == "sandbox" {
		return domain.Invalid("Your current plan does not support batch upload, please upgrade your plan.")
	}
	if count > s.Files.Limits.Batch {
		return domain.Invalid(fmt.Sprintf("You have reached the batch upload limit of %d.", s.Files.Limits.Batch))
	}
	q := sub.Quotas["documents_upload_quota"]
	if q.Limit > 0 {
		d.MaxDocuments = q.Limit
		if q.Size+float64(count) > float64(q.Limit) {
			return domain.Invalid(fmt.Sprintf("You have reached the limit of your subscription. Only %d documents can be uploaded.", max(0, q.Limit-int64(q.Size))))
		}
	}
	return nil
}

func (s *Service) Import(ctx context.Context, a domain.Scope, d domain.DocumentWrite) (domain.Object, error) {
	if !a.Service() && a.Role == "normal" {
		return nil, domain.ErrForbidden
	}
	var current domain.Object
	var err error
	if a.Dataset != "" {
		current, err = s.Store.Dataset(ctx, a)
		if err != nil {
			return nil, err
		}
	}
	if err = d.Prepare(a, current, s.SegmentLimit); err != nil {
		return nil, err
	}
	if d.Original != "" {
		if _, err = s.Store.Document(ctx, a, d.Original, "only"); err != nil {
			return nil, err
		}
	}
	if err = s.importLimits(ctx, a, &d); err != nil {
		return nil, err
	}
	if err = s.authorizeSources(ctx, a, d.Sources); err != nil {
		return nil, err
	}
	modelScope := a
	if domain.Text(current["indexing_technique"]) == "" {
		modelScope.Dataset = ""
	}
	if err = s.prepareModels(ctx, modelScope, &d.Config); err != nil {
		return nil, err
	}
	if d.Technique == "high_quality" && d.Retrieval == nil && domain.Text(current["indexing_technique"]) == "" {
		d.Config.Retrieval = domain.Object{"search_method": "semantic_search", "reranking_enable": false,
			"reranking_model": domain.Object{"reranking_provider_name": "", "reranking_model_name": ""}, "top_k": 4, "score_threshold_enabled": false}
	}
	var upload domain.Upload
	if d.Input != nil {
		upload, err = s.Files.Save(ctx, a, *d.Input, true)
		if err != nil {
			return nil, err
		}
		d.Sources[0].Info["upload_file_id"] = upload.ID
	}
	batch, err := s.Store.Import(ctx, a, d)
	if err != nil {
		if upload.ID != "" {
			err = errors.Join(err, s.Files.Discard(ctx, upload))
		}
		return nil, err
	}
	if a.Service() || a.OpenAPI {
		if len(batch.Documents) == 0 {
			return nil, domain.ErrDocument
		}
		return domain.Object{"document": batch.Documents[0], "batch": batch.Batch}, nil
	}
	if a.Dataset == "" && a.RBAC {
		if err = s.Auth.Enterprise.SyncCreator(ctx, a.Tenant, a.Account, "dataset", batch.Dataset); err != nil {
			return nil, err
		}
	}
	a.Dataset = batch.Dataset
	dataset, err := s.Detail(ctx, a)
	if err != nil {
		return nil, err
	}
	return domain.Object{"dataset": dataset, "documents": batch.Documents, "batch": batch.Batch}, nil
}
