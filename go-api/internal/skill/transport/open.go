package transport

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func (a API) RegisterOpenAPI(handle func(string, identity.OpenPolicy, func(http.ResponseWriter, *http.Request, identity.OpenCaller))) {
	policy := identity.OpenPolicy{Personal: true, Workspace: true, Grant: true, Skills: true}
	handle("import.skill", policy, a.open("skill_edit", a.openImport))
	handle("get.skill", policy, a.open("skill_view", a.openList))
	handle("describe.skill", policy, a.open("skill_view", a.openDescribe))
	handle("get.skill.version", policy, a.open("skill_view", a.openVersions))
	handle("export.skill", policy, a.open("skill_view", a.openExport))
	handle("publish.skill", policy, a.open("skill_publish", a.openPublish))
}

func (a API) open(scene string, fn handler) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, caller identity.OpenCaller) {
		sub := identity.ConsoleSubject{Workspace: *caller.Workspace, AccountID: caller.Account}
		allowed, err := a.allowed(r.Context(), sub, scene)
		if err != nil {
			writeError(w, err)
			return
		}
		if !allowed {
			httpserver.WriteError(w, 403, "forbidden", "insufficient workspace role")
			return
		}
		if id := r.PathValue("skill_id"); id != "" {
			parsed, err := uuid.Parse(id)
			if err != nil {
				httpserver.WriteJSON(w, 404, map[string]any{"status": 404, "code": "skill_not_found", "message": "No skill with this id exists in this workspace.", "hint": "List them with get.skill."})
				return
			}
			r.SetPathValue("skill_id", parsed.String())
		}
		if err = fn(w, r, domain.Scope{Tenant: sub.ID, Account: sub.AccountID}); err != nil {
			openFailure(w, err, sub.ID)
		}
	}
}

func openFailure(w http.ResponseWriter, err error, tenant string) {
	var e *domain.Failure
	if !errors.As(err, &e) {
		writeError(w, err)
		return
	}
	status, code := e.Status, e.Code
	out := map[string]any{"message": e.Message}
	switch code {
	case "skill_not_found":
		out["hint"] = "List them with get.skill."
	case "skill_version_not_found":
		out["hint"] = "List them with get.skill.version."
	case "skill_name_mismatch":
	case "skill_name_conflict":
		status = 409
		if id, ok := e.Details["skill_id"]; ok {
			out["hints"] = []any{hint("Overwrite the existing skill instead", "import.skill", map[string]any{"workspace_id": tenant, "skill_id": id, "files": nil})}
		} else if name, ok := e.Details["name"]; ok {
			out["hints"] = []any{hint("Find the skill that has this name", "get.skill", map[string]any{"workspace_id": tenant, "keyword": name})}
		}
	case "skill_conflict":
		status, code = 409, "draft_changed"
	case "archive_too_large", "too_many_files", "skill_too_large":
		status, code = 413, "request_entity_too_large"
	case "missing_skill_md", "invalid_skill_md", "missing_skill_name", "invalid_skill_name", "missing_skill_description", "invalid_skill_description", "invalid_skill_package", "duplicate_file_path", "file_path_conflict", "invalid_skill_file":
		status, code = 400, "skill_package_invalid"
	default:
		code = "skill_request_rejected"
	}
	details := []httpserver.InvalidInput{{Type: e.Code, Loc: []any{}, Message: e.Message}}
	for _, key := range slices.Sorted(maps.Keys(e.Details)) {
		details = append(details, httpserver.InvalidInput{Type: e.Code, Loc: []any{key}, Message: fmt.Sprint(e.Details[key])})
	}
	out["status"], out["code"], out["details"] = status, code, details
	httpserver.WriteJSON(w, status, out)
}

func hint(summary, op string, input map[string]any) map[string]any {
	return map[string]any{"summary": summary, "op": op, "input": input, "form": nil}
}
