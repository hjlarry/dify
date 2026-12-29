package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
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
