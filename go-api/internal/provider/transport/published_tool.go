package transport

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

var workflowToolName = regexp.MustCompile("^[a-zA-Z0-9_]+$")

func (a API) registerPublishedTools(mux *http.ServeMux) {
	for _, op := range []string{"create", "update", "delete", "get", "tools"} {
		method, scene := "POST", "tool_manage"
		if op == "get" || op == "tools" {
			method, scene = "GET", ""
		}
		a.handle(mux, method, "tool-provider/workflow/"+op, scene, a.publishedTool(op, false))
	}
}

func toolString(b *httpserver.OpenBody, key string) string {
	if text := b.String(key, true, 0); text != nil {
		return *text
	}
	return ""
}

func toolJSON(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func emojiIcon(b *httpserver.OpenBody, strict bool) string {
	raw, present := b.Take("icon", true)
	if !present {
		return ""
	}
	v, ok := raw.(object)
	if !ok {
		b.Reject("icon", "model_type", "Input should be a valid dictionary")
		return ""
	}
	out := object{}
	for _, key := range []string{"background", "content"} {
		s, ok := v[key].(string)
		if !ok {
			b.RejectAt([]any{"icon", key}, "string_type", "Input should be a valid string")
		}
		out[key] = s
	}
	if strict {
		for k := range v {
			if _, ok := out[k]; !ok {
				b.RejectAt([]any{"icon", k}, "extra_forbidden", "Extra inputs are not permitted")
			}
		}
	}
	return toolJSON(out)
}

func toolLabels(b *httpserver.OpenBody) []string {
	raw, _ := b.Take("labels", false)
	if raw == nil {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		b.Reject("labels", "list_type", "Input should be a valid list")
	}
	labels := make([]string, 0, len(list))
	for i, v := range list {
		label, ok := v.(string)
		if !ok {
			b.RejectAt([]any{"labels", i}, "string_type", "Input should be a valid string")
		}
		labels = append(labels, label)
	}
	return labels
}

func workflowParams(b *httpserver.OpenBody) string {
	raw, present := b.Take("parameters", false)
	if !present {
		return "[]"
	}
	list, ok := raw.([]any)
	if !ok {
		b.Reject("parameters", "list_type", "Input should be a valid list")
	}
	data := make([]object, 0, len(list))
	for i, row := range list {
		value, ok := row.(object)
		if !ok {
			b.RejectAt([]any{"parameters", i}, "model_type", "Input should be a valid dictionary")
			continue
		}
		out := object{}
		for _, k := range []string{"name", "description", "form"} {
			s, ok := value[k].(string)
			if !ok {
				b.RejectAt([]any{"parameters", i, k}, "string_type", "Input should be a valid string")
				continue
			}
			if k == "form" && s != "llm" && s != "schema" && s != "form" {
				b.RejectAt([]any{"parameters", i, k}, "enum", "Input should be 'schema', 'form' or 'llm'")
			}
			out[k] = s
		}
		data = append(data, out)
	}
	return toolJSON(data)
}

func readPublication(w http.ResponseWriter, r *http.Request, op string, open bool) (domain.StoredProvider, bool) {
	p := domain.StoredProvider{ID: r.PathValue("workflow_tool_id")}
	if open && op == "delete" {
		return p, true
	}
	model := "WorkflowToolSetPayload"
	if op == "create" {
		model = "WorkflowToolCreatePayload"
	}
	b, ok := httpserver.ReadOpenBody(w, r, model, bodyLimit)
	if !ok {
		return p, false
	}
	if op == "create" {
		p.Workflow.App = toolString(b, "workflow_app_id")
		if p.Workflow.App != "" && uuid.Validate(p.Workflow.App) != nil {
			b.Reject("workflow_app_id", "value_error", "Value error, invalid uuid")
		}
	} else if !open {
		p.ID = toolString(b, "workflow_tool_id")
		if uuid.Validate(p.ID) != nil {
			b.Reject("workflow_tool_id", "value_error", "Value error, invalid uuid")
		}
	}
	if op != "delete" {
		p.Name = toolString(b, "name")
		if !workflowToolName.MatchString(p.Name) {
			b.Reject("name", "value_error", "Value error, name must be alphanumeric or contain underscores")
		}
		p.Label = toolString(b, "label")
		p.Icon = emojiIcon(b, open)
		p.Description = toolString(b, "description")
		p.Workflow.Parameters = workflowParams(b)
		if v := b.String("privacy_policy", false, 0); v != nil {
			p.Workflow.Privacy = *v
		}
		p.Labels = toolLabels(b)
	}
	if open {
		return p, b.Valid(w)
	}
	return p, b.ValidFields(w)
}

func (a API) publishedTool(op string, open bool) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		ctx := r.Context()
		id, app := r.PathValue("workflow_tool_id"), ""
		status := http.StatusOK
		if op == "get" || op == "tools" {
			if !open {
				id = r.URL.Query().Get("workflow_tool_id")
				if op == "get" && id == "" {
					app = r.URL.Query().Get("workflow_app_id")
				}
				if id == "" && app == "" {
					return domain.ErrInvalid
				}
			}
		} else {
			p, ok := readPublication(w, r, op, open)
			if !ok {
				return nil
			}
			var err error
			if open && op != "create" {
				_, err = a.Service.Store.PublishedTool(ctx, sc.Tenant, p.ID, "")
				if err != nil {
					return publicationError(w, open, err)
				}
			}
			if op == "delete" {
				err = a.Service.Store.UnpublishTool(ctx, sc, p.ID)
				if !open && errors.Is(err, domain.ErrMissing) {
					err = nil
				}
			} else {
				id, err = a.Service.PublishTool(ctx, sc, p)
				if op == "create" {
					status = http.StatusCreated
				}
			}
			if err != nil {
				return publicationError(w, open, err)
			}
			if !open || op == "delete" {
				httpserver.WriteJSON(w, 200, object{"result": "success"})
				return nil
			}
		}
		out, err := a.Service.PublishedTool(ctx, sc, id, app)
		if err != nil {
			return publicationError(w, open, err)
		}
		if op == "tools" {
			httpserver.WriteJSON(w, status, []any{out["tool"]})
		} else {
			httpserver.WriteJSON(w, status, out)
		}
		return nil
	}
}
func publicationError(w http.ResponseWriter, open bool, err error) error {
	if open && errors.Is(err, domain.ErrMissing) {
		httpserver.WriteJSON(w, 404, object{"code": "provider_not_found", "status": 404, "message": "Tool not found", "hint": "Provider ids look like langgenius/openai/openai; get.plugin shows them under provides."})
		return nil
	}
	return err
}
