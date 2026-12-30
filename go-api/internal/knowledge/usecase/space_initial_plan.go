package usecase

import (
	"cmp"
	"maps"
	"strings"
	"unicode"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type initialPlan struct {
	data          domain.Object
	provider      domain.SourceProvider
	kind, request string
	preview       domain.Object
}

func prepareInitial(job domain.InitialSource) (initialPlan, error) {
	var p initialPlan
	model := ""
	switch job.Payload["kind"] {
	case "website_crawl":
		model = "InitialWebsiteSourcePayload"
		p.kind = "website"
	case "online_document":
		model = "InitialOnlineDocumentSourcePayload"
		p.kind = "online-document"
	case "online_drive":
		model = "InitialOnlineDriveSourcePayload"
		p.kind = "online-drive"
	default:
		return p, domain.ErrProductRequest
	}
	data, err := productResponse("KnowledgeFS"+model, job.Payload)
	if err != nil || validateInitialSource(data) != nil {
		return p, domain.ErrProductRequest
	}
	p.data = data
	p.request = "initial-source:" + job.Command
	p.provider = domain.SourceProvider{Plugin: productText(data, "plugin_id"), Name: productText(data, "provider")}
	if p.kind == "website" {
		p.request = "initial-website-source:" + job.Command
		if p.provider.Plugin == "" {
			normalized := strings.Map(func(r rune) rune {
				if unicode.IsLetter(r) || unicode.IsNumber(r) {
					return unicode.ToLower(r)
				}
				return -1
			}, p.provider.Name)
			legacy, err := domain.LookupSource(normalized)
			if err != nil || legacy.DefaultURL == "" {
				return p, domain.ErrSourceCredential
			}
			p.provider.Plugin = legacy.Plugin
		}
		fp, err := sourceFingerprint(data)
		if err != nil {
			return p, err
		}
		var urls, canonical []any
		for _, item := range data["selection"].([]any) {
			row := item.(domain.Object)
			urls = append(urls, row["source_url"])
			canonical = append(canonical, row["canonical_url"])
		}
		p.preview = domain.Object{"configurationFingerprint": fp, "requestedSourceUrls": urls, "canonicalSourceUrls": canonical}
	}
	return p, nil
}

func (p initialPlan) providerID() string { return "plugin-daemon-" + p.kind }

func (p initialPlan) configuration(credential string) domain.Object {
	return domain.Object{"credentialId": credential, "datasource": p.data["datasource"], "pluginId": p.provider.Plugin, "provider": p.provider.Name, "providerKind": p.kind}
}

func (p initialPlan) source(credential, connection string) (domain.Object, error) {
	metadata := domain.Object{"clientRequestId": p.request, "preview": true, "providerId": p.providerID(), "providerKind": p.kind, "providerName": cmp.Or(productText(p.data, "provider_display_name"), p.provider.Name)}
	if parameters, ok := p.data["parameters"]; ok {
		metadata["datasourceParameterMode"] = "exact"
		metadata["parameters"] = parameters
	}
	body := domain.Object{"name": p.data["name"], "metadata": metadata, "connectionId": connection, "status": "disabled", "type": "connector", "uri": "connector://" + connection}
	if p.kind == "website" {
		maps.Copy(metadata, p.configuration(credential))
		options := p.data["crawl_options"].(domain.Object)
		metadata["crawlOptions"] = domain.Object{"includeSubpages": options["include_subpages"], "limit": options["limit"]}
		metadata["initialPreview"] = p.preview
		body["type"], body["uri"] = "web", p.data["root_url"]
	}
	return productPayload("SourceCreatePayload", body)
}

func (p initialPlan) workflow() (string, domain.ProductCall, error) {
	selection := p.data["selection"].([]any)
	operation, model, suffix := "importSourceWorkflow", "SourceWorkflowImportPayload", ":connector-import"
	body := domain.Object{"kind": p.kind + "-import", "items": selection}
	if p.kind == "website" {
		operation, model, suffix = "importSelectedSourceCrawl", "CrawlImportPayload", ":crawl-import"
		body = domain.Object{"sourceUrls": p.preview["requestedSourceUrls"]}
		if job := productText(p.data, "preview_job_id"); job != "" {
			if p.data["preview_configuration_fingerprint"] == nil {
				return "", domain.ProductCall{}, domain.ErrProductRequest
			}
			operation, model = "consumeNamespaceSourcePreview", "NamespacePreviewConsumePayload"
			ids := make([]any, 0, len(selection))
			for _, item := range selection {
				id := productText(item.(domain.Object), "page_id")
				if id == "" {
					return "", domain.ProductCall{}, domain.ErrProductRequest
				}
				ids = append(ids, id)
			}
			body = domain.Object{"previewJobId": job, "pageIds": ids, "configurationFingerprint": p.data["preview_configuration_fingerprint"]}
		}
	}
	value, err := productPayload(model, body)
	return operation, domain.ProductCall{Payload: value, Idempotency: p.request + suffix}, err
}

func (p initialPlan) syncPolicy() domain.Object {
	mode := productText(p.data, "sync_policy")
	if mode == "daily" {
		mode = "interval"
	}
	return domain.Object{"enabled": mode != "manual", "mode": mode, "customIntervalSeconds": p.data["custom_interval_seconds"]}
}
