package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) workspaceDSL(fn action) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
		ctx := identity.WithConsole(r.Context(), identity.ConsoleSubject{AccountID: c.Account, Workspace: *c.Workspace})
		scope, err := a.Service.Authorize(ctx, "", "app_import_export_dsl", false)
		if err == nil {
			err = fn(w, r.WithContext(ctx), scope)
		}
		if err != nil {
			fail(w, err)
		}
	}
}

func (a API) openCheckDSL(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	b, ok := httpserver.ReadOpenBody(w, r, "DslCheckPayload", 2*dsl.MaxSize)
	if !ok {
		return nil
	}
	raw := b.String("yaml_content", true, 0)
	if app := b.String("app_id", false, 0); app != nil {
		scope.App = *app
	}
	if !b.Valid(w) {
		return nil
	}
	issues, err := a.Service.CheckDSL(r.Context(), scope, *raw)
	if err != nil {
		return err
	}
	valid := true
	for _, issue := range issues {
		if issue.Severity == "error" {
			valid = false
			break
		}
	}
	httpserver.WriteJSON(w, 200, domain.View{"valid": valid, "issues": issues, "hints": []any{}})
	return nil
}

func (a API) openImportDSL(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	b, ok := httpserver.ReadOpenBody(w, r, "AppDslImportPayload", 2*dsl.MaxSize)
	if !ok {
		return nil
	}
	var src usecase.Source
	if raw, ok := b.Take("mode", true); ok {
		src.Mode, _ = raw.(string)
		if src.Mode != "yaml-content" && src.Mode != "yaml-url" {
			b.Reject("mode", "literal_error", "Input should be 'yaml-content' or 'yaml-url'")
		}
	}
	optional := func(key string) string {
		if v := b.String(key, false, 0); v != nil {
			return *v
		}
		return ""
	}
	src.YAML = optional("yaml_content")
	src.URL = optional("yaml_url")
	src.Name = optional("name")
	src.Description = optional("description")
	src.IconType = b.String("icon_type", false, 0)
	src.Icon = b.String("icon", false, 0)
	src.Background = b.String("icon_background", false, 0)
	app := b.String("app_id", false, 0)
	if app != nil {
		src.Target = *app
	}
	expected := b.String("draft_hash", false, 0)
	if !b.Valid(w) {
		return nil
	}
	switch {
	case expected != nil && src.Target == "":
		b.RejectAt([]any{}, "value_error", "Value error, draft_hash is only valid when app_id names the app to overwrite")
	case src.Mode == "yaml-url" && src.URL == "":
		b.RejectAt([]any{}, "value_error", "Value error, yaml_url is required when mode is 'yaml-url'")
	case src.Mode == "yaml-content" && src.YAML == "":
		b.RejectAt([]any{}, "value_error", "Value error, yaml_content is required when mode is 'yaml-content'")
	}
	if !b.ValidFields(w) {
		return nil
	}
	result, issues, err := a.Service.ImportDSL(r.Context(), scope, src, expected)
	if err != nil {
		return err
	}
	if len(issues) > 0 {
		details := make([]httpserver.InvalidInput, len(issues))
		for i, issue := range issues {
			details[i] = httpserver.InvalidInput{Type: issue.Code, Loc: issue.Loc, Message: issue.Message}
		}
		hint := domain.View{"summary": "See every problem, including warnings", "op": "check.console_app.dsl", "input": domain.View{"workspace_id": scope.Tenant, "yaml_content": nil, "app_id": app}}
		httpserver.WriteJSON(w, 422, domain.View{"code": "dsl_invalid", "status": 422, "message": "The DSL has problems the import refuses; each is in details with its location", "details": details, "hints": []domain.View{hint}})
		return nil
	}
	hints := []domain.View{}
	if result.Status == "pending" {
		hints = append(hints, domain.View{"summary": "Confirm the pending import", "op": "confirm.console_app.dsl_import", "form": nil, "input": domain.View{"workspace_id": scope.Tenant, "import_id": result.ID}})
	}
	httpserver.WriteJSON(w, importStatus(result), struct {
		domain.ImportResult
		Hints []domain.View `json:"hints"`
	}{result, hints})
	return nil
}

func (a API) openConfirmDSL(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	result, err := a.Service.Confirm(r.Context(), scope, r.PathValue("import_id"))
	return writeImport(w, result, err)
}
