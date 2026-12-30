package usecase

import (
	"context"
	"errors"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) previewCredential(ctx context.Context, actor domain.Scope, body domain.Object) (domain.SourceCredential, error) {
	p := domain.SourceProvider{Plugin: productText(body, "plugin_id"), Name: productText(body, "provider")}
	c, err := s.Store.SourceCredential(ctx, actor, p, productText(body, "credential_id"), false)
	if errors.Is(err, domain.ErrSourceCredential) {
		return c, domain.ErrProductAccess
	}
	return c, err
}

func (s *Service) StartWebsitePreview(ctx context.Context, actor domain.Scope, raw domain.Object) (domain.Object, error) {
	data, err := productResponse("KnowledgeFSInitialWebsiteSourcePreviewPayload", raw)
	if err != nil {
		return nil, domain.ErrProductRequest
	}
	if _, err = s.previewCredential(ctx, actor, data); err != nil {
		return nil, err
	}
	params, _ := data["parameters"].(domain.Object)
	root := productText(params, "url")
	if strings.TrimSpace(root) == "" {
		return nil, identity.Reject(400, "bad_request", "Website preview URL is required")
	}
	fingerprint, err := sourceFingerprint(data)
	if err != nil {
		return nil, err
	}
	payload := domain.Object{"credentialId": data["credential_id"], "datasource": data["datasource"], "pluginId": data["plugin_id"], "provider": data["provider"], "parameters": params, "rootUrl": root, "configurationFingerprint": fingerprint}
	target := ConsoleProduct(actor.Tenant, actor.Account, "namespace:"+actor.Tenant)
	job, err := s.spaceJSON(ctx, target, "createNamespaceSourcePreview", "", domain.ProductCall{Payload: payload}, "NamespacePreviewJobResponse")
	if err != nil {
		return nil, err
	}
	return productResponse("KnowledgeFSInitialSourcePreviewJobCreateResponse", domain.Object{"job_id": job["job_id"]})
}

func (s *Service) WebsitePreview(ctx context.Context, actor domain.Scope, id string, cancel bool) (domain.Object, error) {
	op := "getNamespaceSourcePreview"
	if cancel {
		op = "cancelNamespaceSourcePreview"
	}
	target := ConsoleProduct(actor.Tenant, actor.Account, "namespace:"+actor.Tenant)
	job, err := s.spaceJSON(ctx, target, op, "", domain.ProductCall{Path: map[string]string{"jobId": id}}, "NamespacePreviewJobResponse")
	if errors.Is(err, domain.SpaceRejection(404)) {
		return nil, identity.Reject(404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
	}
	if err != nil {
		return nil, err
	}
	if job["job_id"] != id {
		return nil, domain.ErrProductUpstream
	}
	status := productText(job, "status")
	out := domain.Object{"job_id": id, "status": status}
	switch status {
	case "queued":
		out["status"] = "pending"
	case "completed", "consumed":
		out["status"] = "completed"
		if !cancel {
			out["result"] = domain.Object{"kind": "website_crawl", "configuration_fingerprint": job["configuration_fingerprint"], "pages": job["pages"]}
		}
	}
	return productResponse("KnowledgeFSInitialSourcePreviewJobResponse", out)
}
