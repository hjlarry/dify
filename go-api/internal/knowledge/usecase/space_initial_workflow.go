package usecase

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (i initialImport) loadWorkflow(ctx context.Context, id string) (domain.Object, error) {
	run, err := i.service.spaceJSON(ctx, i.target, "getSourceWorkflow", id, domain.ProductCall{}, "SourceWorkflowResponse")
	if err == nil && run["id"] != id {
		return nil, domain.ErrRetrieval
	}
	return run, err
}

func (i initialImport) startWorkflow(ctx context.Context, job *domain.InitialSource, source string) (domain.Object, error) {
	op, call, err := i.plan.workflow()
	if err != nil {
		return nil, err
	}
	model := "SourceWorkflowResponse"
	if op == "consumeNamespaceSourcePreview" {
		model = "NamespacePreviewImportResponse"
	}
	reply, err := i.service.spaceJSON(ctx, i.target, op, source, call, model)
	if err != nil {
		var status domain.SpaceRejection
		if i.plan.kind == "website" && errors.As(err, &status) && status != 429 && status != 404 {
			var rejected *domain.ProductFailure
			code, message := "SOURCE_WORKFLOW_FAILED", fmt.Sprintf("KnowledgeFS rejected the product request with HTTP %d", status)
			if errors.As(err, &rejected) && rejected.Details != nil {
				code, message = productText(rejected.Details, "code"), productText(rejected.Details, "message")
			}
			if e := i.disable(ctx, source, domain.Object{"state": "failed", "errorCode": code, "errorMessage": message}); e != nil {
				return nil, e
			}
		}
		return nil, err
	}
	if op == "consumeNamespaceSourcePreview" {
		job.Workflow = productText(reply, "workflow_id")
		return i.loadWorkflow(ctx, job.Workflow)
	}
	job.Workflow = productText(reply, "id")
	return reply, nil
}

func (i initialImport) readSource(ctx context.Context, source string) (domain.Object, error) {
	row, err := i.service.spaceJSON(ctx, i.target, "getSource", source, domain.ProductCall{}, "SourceResponse")
	if err == nil && row["id"] != source {
		return nil, domain.ErrRetrieval
	}
	return row, err
}

func (i initialImport) update(ctx context.Context, source string, version any, state string, metadata domain.Object) (domain.Object, error) {
	body := domain.Object{"metadata": metadata, "status": state, "expectedVersion": version}
	row, err := i.service.spaceJSON(ctx, i.target, "updateSource", source, domain.ProductCall{Payload: body}, "SourceResponse")
	if err == nil && (row["id"] != source || row["status"] != state) {
		return nil, domain.ErrRetrieval
	}
	return row, err
}

func (i initialImport) disable(ctx context.Context, source string, detail domain.Object) error {
	row, err := i.readSource(ctx, source)
	if err != nil {
		return err
	}
	if i.plan.kind == "website" {
		maps.Copy(detail, i.plan.preview)
		detail["syncPolicy"] = i.plan.syncPolicy()
	}
	meta, _ := row["metadata"].(domain.Object)
	if row["status"] == "disabled" && meta["preview"] == false && reflect.DeepEqual(meta["initialImport"], detail) {
		return nil
	}
	_, err = i.update(ctx, source, row["version"], "disabled", domain.Object{"preview": false, "initialImport": detail})
	// Failed compilation schedules asset cleanup before the workflow returns.
	// During that window KnowledgeFS rejects edits to this source with 409.
	// Keep the run ID so the retry reads its result without restarting it.
	if detail["workflowId"] != nil && row["status"] == "disabled" && meta["preview"] == true && errors.Is(err, domain.SpaceRejection(409)) {
		return errInitialPending
	}
	return err
}

func (i initialImport) activate(ctx context.Context, source string) error {
	row, err := i.readSource(ctx, source)
	if err != nil {
		return err
	}
	meta, _ := row["metadata"].(domain.Object)
	if row["status"] != "active" || meta["preview"] != false {
		row, err = i.update(ctx, source, row["version"], "active", domain.Object{"preview": false})
		if err != nil {
			return err
		}
	}
	policy, err := i.service.spaceJSON(ctx, i.target, "getSourceSyncPolicy", source, domain.ProductCall{}, "SourceSyncPolicyResponse")
	var revision any = 0
	switch {
	case err == nil:
		if policy["source_id"] != source {
			return domain.ErrRetrieval
		}
		revision = policy["revision"]
	case !errors.Is(err, domain.SpaceRejection(404)):
		return err
	}
	setting := i.plan.syncPolicy()
	setting["expectedRevision"], setting["expectedSourceVersion"] = revision, row["version"]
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
