package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Read(ctx context.Context, scope domain.Scope, f domain.Filter) (domain.Page, error) {
	args := sqlc.ReadAppsParams{Tenant: scope.Tenant, Account: scope.Account, App: scope.App, Detail: scope.App != "",
		Mode: f.Mode, SortBy: f.Sort, Unrestricted: f.Unrestricted, Permitted: f.Permitted, OnlyMine: f.OnlyMine, Search: f.Search,
		Starred: f.Starred, ApiEnabled: f.APIEnabled, Published: f.Published, Creators: f.Creators, Tags: f.Tags, PageOffset: int32((f.Page - 1) * f.Limit), PageLimit: int32(f.Limit)}
	q := sqlc.New(s.Pool)
	rows, err := q.ReadApps(ctx, args)
	if err != nil {
		return domain.Page{}, err
	}
	page := domain.Page{Page: f.Page, Limit: f.Limit, Data: make([]domain.View, 0, len(rows))}
	if len(rows) == 0 && args.Detail {
		return page, domain.ErrMissing
	}
	if len(rows) == 0 && args.PageOffset > 0 {
		// An empty page has no row on which to return the window count.
		args.PageLimit, args.PageOffset = 1, 0
		first, err := q.ReadApps(ctx, args)
		if err != nil {
			return page, err
		}
		if len(first) > 0 {
			page.Total = first[0].Total
		}
	}
	for _, row := range rows {
		doc, err := view(row, args.Detail)
		if err != nil {
			return page, err
		}
		page.Total = row.Total
		page.Data = append(page.Data, doc)
	}
	page.HasMore = int64(f.Page*f.Limit) < page.Total
	return page, nil
}

func record(raw []byte) (domain.View, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out domain.View
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	for _, key := range []string{"created_at", "updated_at"} {
		if stamp, ok := out[key].(string); ok {
			parsed, err := time.Parse("2006-01-02T15:04:05", stamp)
			if err != nil {
				return nil, err
			}
			out[key] = parsed.Unix()
		}
	}
	return out, nil
}

// Legacy columns store JSON as text. Only expose the public model fields.
func modelConfig(raw []byte, detail bool) (domain.View, error) {
	row, err := record(raw)
	if err != nil || row == nil {
		return nil, err
	}
	out := domain.View{}
	for _, key := range []string{"created_by", "created_at", "updated_by", "updated_at", "pre_prompt"} {
		out[key] = row[key]
	}
	fields := map[string]string{"model": "{}"}
	if detail {
		for _, key := range []string{"prompt_type", "opening_statement", "dataset_query_variable"} {
			out[key] = row[key]
		}
		for _, key := range []string{"suggested_questions_after_answer", "more_like_this", "speech_to_text", "retriever_resource", "text_to_speech", "sensitive_word_avoidance", "file_upload", "agent_mode"} {
			fields[key] = `{"enabled":false}`
		}
		for _, key := range []string{"chat_prompt_config", "completion_prompt_config", "dataset_configs"} {
			fields[key] = "{}"
		}
		for _, key := range []string{"suggested_questions", "user_input_form", "external_data_tools"} {
			fields[key] = "[]"
		}
	}
	for k, d := range fields {
		v, _ := row[k].(string)
		if v == "" || v == "null" {
			v = d
		}
		var val any
		if err := json.Unmarshal([]byte(v), &val); err != nil {
			return nil, fmt.Errorf("invalid stored model field %s: %w", k, err)
		}
		out[k] = val
	}
	return out, nil
}

func view(row sqlc.ReadAppsRow, detail bool) (domain.View, error) {
	workflow, err := record(row.Workflow)
	if err != nil {
		return nil, err
	}
	draft, err := record(row.Draft)
	if err != nil {
		return nil, err
	}
	model, err := modelConfig(row.ModelConfig, detail)
	if err != nil {
		return nil, err
	}
	current := draft
	if current == nil {
		current = workflow
	}
	doc := domain.View{
		"id": row.ID, "mode": row.Mode, "name": row.Name, "description": row.Description, "icon_type": row.IconType, "icon": row.Icon,
		"icon_background": row.IconBackground, "use_icon_as_answer_icon": row.UseIconAsAnswerIcon, "max_active_requests": row.MaxActiveRequests,
		"created_by": row.CreatedBy, "created_at": row.CreatedAt.Time.Unix(), "updated_by": row.UpdatedBy, "updated_at": row.UpdatedAt.Time.Unix(),
		"maintainer": row.Maintainer, "bound_agent_id": row.BoundAgentID, "app_id": nil, "tags": json.RawMessage(row.Tags), "access_mode": nil,
		"workflow": workflow, "workflow_type": current["type"], "workflow_kind": current["kind"], "model_config": model,
	}
	if !detail {
		doc["create_user_name"], doc["author_name"] = row.Author, row.Author
		doc["is_starred"], doc["has_draft_trigger"] = row.IsStarred, draft["triggers"]
		if row.Description == "" && model != nil {
			if prompt, ok := model["pre_prompt"].(string); ok {
				doc["description"] = strings.TrimSpace(prompt)
			}
		}
		return doc, nil
	}
	site, err := record(row.Site)
	if err != nil {
		return nil, err
	}
	if site != nil {
		delete(site, "id")
		delete(site, "app_id")
		delete(site, "status")
		site["access_token"] = site["code"]
	}
	doc["site"], doc["tracing"] = site, row.Tracing
	doc["enable_site"], doc["enable_api"] = row.EnableSite, row.EnableApi
	doc["deleted_tools"] = []any{}
	return doc, nil
}
