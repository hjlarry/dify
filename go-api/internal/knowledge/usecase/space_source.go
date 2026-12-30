package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type sourceSession struct {
	service *Service
	target  ProductTarget
}

func (i sourceSession) loadWorkflow(ctx context.Context, id string) (domain.Object, error) {
	run, err := i.service.spaceJSON(ctx, i.target, "getSourceWorkflow", id, domain.ProductCall{}, "SourceWorkflowResponse")
	if err == nil && run["id"] != id {
		return nil, domain.ErrRetrieval
	}
	return run, err
}

func (i sourceSession) readSource(ctx context.Context, source string) (domain.Object, error) {
	row, err := i.service.spaceJSON(ctx, i.target, "getSource", source, domain.ProductCall{}, "SourceResponse")
	if err == nil && row["id"] != source {
		return nil, domain.ErrRetrieval
	}
	return row, err
}

func (i sourceSession) update(ctx context.Context, source string, version any, state string, metadata domain.Object) (domain.Object, error) {
	body := domain.Object{"metadata": metadata, "status": state, "expectedVersion": version}
	row, err := i.service.spaceJSON(ctx, i.target, "updateSource", source, domain.ProductCall{Payload: body}, "SourceResponse")
	if err == nil && (row["id"] != source || row["status"] != state) {
		return nil, domain.ErrRetrieval
	}
	return row, err
}

func (i sourceSession) policyRevision(ctx context.Context, source string) (int64, error) {
	policy, err := i.service.spaceJSON(ctx, i.target, "getSourceSyncPolicy", source, domain.ProductCall{}, "SourceSyncPolicyResponse")
	if errors.Is(err, domain.SpaceRejection(404)) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if policy["source_id"] != source {
		return 0, domain.ErrRetrieval
	}
	return spaceMetadataRevision(policy["revision"]), nil
}

func (i sourceSession) replacePolicy(ctx context.Context, source string, revision int64, version any, setting domain.Object) error {
	setting["expectedRevision"], setting["expectedSourceVersion"] = revision, version
	body, err := productPayload("SourceSyncPolicyPayload", setting)
	if err != nil {
		return err
	}
	result, err := i.service.spaceJSON(ctx, i.target, "updateSourceSyncPolicy", source, domain.ProductCall{Payload: body}, "SourceSyncPolicyResponse")
	if err == nil && result["source_id"] != source {
		return domain.ErrRetrieval
	}
	return err
}
