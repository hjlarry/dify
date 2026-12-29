package transport

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func describeFields(w http.ResponseWriter, r *http.Request) (map[string]bool, bool) {
	q := r.URL.Query()
	fields := map[string]bool{}
	valid := map[string]bool{"info": true, "parameters": true, "input_schema": true}
	unknown := map[string]bool{}
	for _, item := range strings.Split(q.Get("fields"), ",") {
		name := strings.TrimSpace(item)
		if name == "" {
			continue
		}
		if valid[name] {
			fields[name] = true
		} else {
			unknown[name] = true
		}
	}
	var details []httpserver.InvalidInput
	if len(unknown) > 0 {
		names := slices.Sorted(maps.Keys(unknown))
		for i, s := range names {
			names[i] = "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'", "\n", "\\n", "\r", "\\r", "\t", "\\t").Replace(s) + "'"
		}
		details = append(details, httpserver.InvalidInput{Type: "value_error", Loc: []string{"fields"}, Message: "Value error, unknown field(s): [" + strings.Join(names, ", ") + "]"})
	}
	for _, name := range slices.Sorted(maps.Keys(q)) {
		if name != "fields" {
			details = append(details, httpserver.InvalidInput{Type: "extra_forbidden", Loc: []string{name}, Message: "Extra inputs are not permitted"})
		}
	}
	if len(details) > 0 {
		httpserver.ValidationFailed(w, details...)
		return nil, false
	}
	if q.Get("fields") == "" {
		return valid, true
	}
	return fields, true
}

func settingsHints(app *identity.OpenAppTarget, enterprise bool) []domain.View {
	suffix := strings.ReplaceAll(app.Mode, "-", "_")
	extra := ""
	if app.Mode == "agent" {
		extra = ".agent"
	}
	ops := []string{"describe.app_info." + suffix, "describe.webapp." + suffix, "describe.service_api" + extra}
	if enterprise {
		ops = append(ops, "describe.webapp_access"+extra)
	}
	out := make([]domain.View, len(ops))
	for i, op := range ops {
		out[i] = domain.View{"op": op, "summary": "Read this setting", "input": domain.View{"app_id": app.AppID}, "form": nil}
	}
	return out
}

func (a API) describeOpenApp(w http.ResponseWriter, r *http.Request, caller identity.OpenCaller) {
	fields, ok := describeFields(w, r)
	if !ok {
		return
	}
	app := caller.App
	out := domain.View{"info": nil, "parameters": nil, "input_schema": nil, "hints": []domain.View{}}
	if caller.Account != "" {
		out["hints"] = settingsHints(app, a.Service.Auth.Config.Edition == "ENTERPRISE")
	}
	if fields["info"] {
		var updated any
		if app.UpdatedAt != nil {
			updated = openTime(*app.UpdatedAt)
		}
		out["info"] = domain.View{"id": app.AppID, "name": app.Name, "description": app.Description, "mode": app.Mode,
			"updated_at": updated, "service_api_enabled": app.Enabled, "is_agent": app.Mode == "agent-chat" || app.Mode == "advanced-chat"}
	}
	if fields["parameters"] || fields["input_schema"] {
		p, err := a.Service.OpenParameters(r.Context(), *app, a.Files.Limits)
		if err != nil {
			fail(w, err)
			return
		}
		if fields["input_schema"] {
			out["input_schema"] = domain.OpenInputSchema(app.Mode, p)
		}
		if fields["parameters"] {
			if p == nil {
				p = domain.View{"opening_statement": nil, "suggested_questions": []any{}, "user_input_form": []any{}, "file_upload": nil, "system_parameters": domain.View{}}
			}
			out["parameters"] = p
		}
	}
	httpserver.WriteJSON(w, 200, out)
}
