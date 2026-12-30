package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) ImportSource(ctx context.Context, t ProductTarget, source, key string, raw domain.Object) (domain.Object, error) {
	input, err := productPayload("AsyncSourceImportPayload", raw)
	if err != nil {
		return nil, err
	}
	return (sourceSession{s, t}).startImport(ctx, source, key, input, nil)
}

// Reselection commits update the source and policy inside KnowledgeFS.
// Direct imports have to attach their pending marker after submission.
func (i sourceSession) startImport(ctx context.Context, source, key string, input, update domain.Object) (domain.Object, error) {
	kind := productText(input, "kind")
	policy, ok := input["syncPolicy"].(domain.Object)
	if !ok {
		return nil, domain.ErrProductRequest
	}
	marker := domain.ImportMarker{Kind: kind, Policy: domain.Object{"enabled": policy["enabled"], "mode": policy["mode"], "customIntervalSeconds": policy["customIntervalSeconds"]}}
	var op string
	resource := source
	var body domain.Object
	switch kind {
	case "crawl-preview-selection":
		preview := productText(input, "previewWorkflowId")
		run, err := i.loadWorkflow(ctx, preview)
		if err != nil {
			return nil, err
		}
		if run["source_id"] != source {
			return nil, domain.ErrPreviewSource
		}
		op, resource, marker.Preview = "selectCrawlPreviewPages", preview, &preview
		body = domain.Object{"pageIds": input["pageIds"]}
	case "website-crawl-import":
		op = "importSelectedSourceCrawl"
		body = domain.Object{"sourceUrls": input["sourceUrls"], "replaceExistingSelection": true}
	case "online-document-import", "online-drive-import":
		op = "importSourceWorkflow"
		body = domain.Object{"kind": kind, "items": input["items"]}
	default:
		return nil, domain.ErrProductRequest
	}
	if update != nil {
		body["sourceUpdate"], body["desiredSyncPolicy"] = update, policy
	}
	run, err := i.service.spaceJSON(ctx, i.target, op, resource, domain.ProductCall{Payload: body, Idempotency: key}, "SourceWorkflowResponse")
	if err != nil {
		return nil, err
	}
	if run["source_id"] != source || productText(run, "id") == "" {
		return nil, domain.ErrProductUpstream
	}
	marker.Workflow = productText(run, "id")
	if update == nil {
		if err = i.markPending(ctx, source, marker); err != nil {
			return nil, err
		}
	}
	if err = i.enqueueFinish(ctx, source, marker.Workflow); err != nil {
		return nil, err
	}
	return run, nil
}

func (s *Service) RetrySourceImport(ctx context.Context, t ProductTarget, runID string) (domain.Object, error) {
	session := sourceSession{s, t}
	run, err := session.loadWorkflow(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run["state"] != "completed" {
		run, err = s.spaceJSON(ctx, t, "retrySourceWorkflow", runID, domain.ProductCall{}, "SourceWorkflowResponse")
		if errors.Is(err, domain.SpaceRejection(409)) {
			conflict := err
			run, err = session.loadWorkflow(ctx, runID)
			if err == nil && run["state"] != "completed" {
				return nil, conflict
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if err = session.resumeImport(ctx, run); err != nil {
		return nil, err
	}
	return run, nil
}
