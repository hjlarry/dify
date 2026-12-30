package usecase

import (
	"context"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

const previewLimit = 200

var errPreviewComplete = errors.New("source preview result is full")

func (s *Service) PreviewSource(ctx context.Context, actor domain.Scope, raw domain.Object) (domain.Object, error) {
	data, err := productResponse("KnowledgeFSInitialSourcePreviewPayload", raw)
	if err != nil {
		return nil, domain.ErrProductRequest
	}
	credential, err := s.previewCredential(ctx, actor, data)
	if err != nil {
		return nil, err
	}
	id, err := provider.ParseID(productText(data, "plugin_id") + "/" + productText(data, "provider"))
	if err != nil || s.SourcePlugins == nil {
		return nil, domain.ErrProductOperation
	}
	kind, name := productText(data, "kind"), productText(data, "datasource")
	plugin, err := s.SourcePlugins.Datasource(ctx, actor.Tenant, id)
	if err != nil || plugin.ID != id || plugin.Identifier == "" || !plugin.Declares(kind, name) {
		return nil, domain.ErrProductOperation
	}
	dispatch, err := s.openSourceCredential(ctx, actor, sourceProvider(id), false, credential, plugin)
	if err != nil || len(dispatch.Credentials) == 0 {
		return nil, domain.ErrProductAccess
	}
	params, _ := data["parameters"].(domain.Object)
	req := provider.DatasourceRequest{Dispatch: dispatch, Datasource: name, Operation: provider.DocumentPages, Input: params}
	result := domain.Object{"kind": kind}
	var rows []any
	field := "documents"
	if kind == "online_drive" {
		field = "files"
		req.Operation, req.Input = provider.DriveBrowse, drivePreviewRequest(params)
	}
	err = s.SourcePlugins.InvokeDatasource(ctx, req, func(msg domain.Object) error {
		groups, _ := msg["result"].([]any)
		if next := productText(msg, "next_cursor"); next != "" {
			result["next_cursor"] = next
		}
		for _, v := range groups {
			group, _ := v.(domain.Object)
			if kind == "online_document" {
				if next := productText(group, "next_cursor"); next != "" {
					result["next_cursor"] = next
				}
				rows = previewDocuments(rows, group, id.Name)
			} else {
				if next, _ := group["next_page_parameters"].(domain.Object); group["is_truncated"] == true && len(next) > 0 {
					result["next_page_parameters"] = next
				}
				rows = previewFiles(rows, group)
			}
			if len(rows) >= previewLimit {
				return errPreviewComplete
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errPreviewComplete) {
		return nil, domain.ErrProductUpstream
	}
	if rows != nil {
		result[field] = rows
	}
	return productResponse("KnowledgeFSInitialSourcePreviewResponse", result)
}

func drivePreviewRequest(params domain.Object) domain.Object {
	limit := int64(previewLimit)
	if n, ok := domain.SpaceRevisionValue(params["max_keys"]); ok || n < 0 {
		limit = min(limit, max(1, n))
	}
	req := domain.Object{"prefix": productText(params, "prefix"), "bucket": nil, "next_page_parameters": nil, "max_keys": limit}
	if v, ok := params["bucket"].(string); ok {
		req["bucket"] = v
	}
	if v, ok := params["next_page_parameters"].(domain.Object); ok {
		req["next_page_parameters"] = v
	}
	return req
}

func previewDocuments(out []any, group domain.Object, fallback string) []any {
	workspace := productText(group, "workspace_id")
	if workspace == "" {
		workspace = fallback
	}
	pages, _ := group["pages"].([]any)
	for _, item := range pages {
		page, _ := item.(domain.Object)
		id, _ := pyjson.CompactASCII([]string{workspace, productText(page, "page_id")})
		out = append(out, domain.Object{"workspace_id": workspace, "workspace_name": group["workspace_name"], "page_id": page["page_id"],
			"name": page["page_name"], "type": page["type"], "last_edited_time": page["last_edited_time"], "has_children": page["has_children"], "parent_id": page["parent_id"], "provider_item_id": id})
		if len(out) >= previewLimit {
			break
		}
	}
	return out
}

func previewFiles(out []any, group domain.Object) []any {
	bucket := productText(group, "bucket")
	files, _ := group["files"].([]any)
	if bucket != "" && len(files) == 0 {
		id, _ := pyjson.CompactASCII([]string{bucket, ""})
		return append(out, domain.Object{"bucket": bucket, "id": "", "name": bucket, "provider_item_id": id, "size": 0, "type": "bucket"})
	}
	for _, v := range files {
		file, _ := v.(domain.Object)
		id, _ := pyjson.CompactASCII([]string{bucket, productText(file, "id")})
		row := domain.Object{"bucket": group["bucket"], "id": file["id"], "name": file["name"], "provider_item_id": id, "size": file["size"], "type": file["type"]}
		if strings.Contains(productText(file, "type"), "/") {
			row["mime_type"] = file["type"]
		}
		out = append(out, row)
		if len(out) >= previewLimit {
			break
		}
	}
	return out
}
