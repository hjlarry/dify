package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// ProductWrite is defined by a route, never by the submitted JSON.
type ProductWrite struct {
	Operation, Input, Reply string
	Idempotent              bool
}

func (s *Service) WriteProduct(ctx context.Context, t ProductTarget, cmd ProductWrite, resource string, raw domain.Object, call domain.ProductCall) (domain.Object, error) {
	op, ok := domain.ProductSpec(cmd.Operation)
	if !ok || op.Method == "GET" || op.Transport != "json" || call.Payload != nil {
		return nil, domain.ErrProductRequest
	}
	if cmd.Operation == "cancelBackgroundTask" || cmd.Operation == "retryBackgroundTask" {
		if productModels["KnowledgeFSBackgroundTaskResponse"].Properties["task_kind"].Validate(call.Path["taskKind"]) != nil {
			return nil, domain.ErrProductRequest
		}
	}
	if cmd.Idempotent {
		if err := domain.ProductIdempotency(call.Idempotency); err != nil {
			return nil, err
		}
	}
	if cmd.Input != "" {
		body, err := productPayload(cmd.Input, raw)
		if err != nil {
			return nil, productValidation(cmd.Input, raw)
		}
		if cmd.Operation == "importSourceWorkflow" && cmd.Input != "SourceWorkflowImportPayload" {
			body, err = durableImport(body)
			if err != nil {
				return nil, err
			}
		}
		// Session creation carries its idempotency key in the signed space's
		// request body. Later calls name that space in the body as well.
		if cmd.Operation == "createUploadSession" {
			if !cmd.Idempotent {
				return nil, domain.ErrProductRequest
			}
			body["idempotencyKey"] = call.Idempotency
			call.Idempotency = ""
		}
		call.Payload = qualityRequest(cmd.Operation, body, raw)
	}
	research := cmd.Operation == "createResearchTask" || cmd.Operation == "planResearchTask"
	if op.Resource == "upload_session" || research {
		g, err := s.productGrant(ctx, t, cmd.Operation, resource)
		if err != nil {
			return nil, err
		}
		body, ok := call.Payload.(domain.Object)
		if !ok {
			return nil, domain.ErrProductRequest
		}
		if research {
			if err = s.checkQueryImages(ctx, t, body, cmd.Operation == "createResearchTask" || t.Channel == "service"); err != nil {
				return nil, err
			}
		}
		body["knowledgeSpaceId"] = g.Space
		result, err := s.readProduct(ctx, g, call, cmd.Reply)
		if err != nil {
			return nil, err
		}
		if session, ok := result["session"].(domain.Object); ok && session["id"] != resource {
			return nil, domain.ErrRetrieval
		}
		return result, nil
	}
	return s.spaceJSON(ctx, t, cmd.Operation, resource, call, cmd.Reply)
}

// The Service API page and file shortcuts create durable workflows. The
// provider ID is a compact JSON pair, including Python's ASCII escaping.
func durableImport(input domain.Object) (domain.Object, error) {
	kind, group, key := "online-document-import", "workspaceId", "pageId"
	items, ok := input["pages"].([]any)
	if !ok {
		items, _ = input["files"].([]any)
		kind, group, key = "online-drive-import", "bucket", "id"
	}
	for _, v := range items {
		item, ok := v.(domain.Object)
		if !ok {
			return nil, domain.ErrProductRequest
		}
		id, err := pyjson.CompactASCII([]string{productText(item, group), productText(item, key)})
		if err != nil {
			return nil, domain.ErrProductRequest
		}
		item["providerItemId"] = id
	}
	return productPayload("SourceWorkflowImportPayload", domain.Object{"kind": kind, "items": items})
}
