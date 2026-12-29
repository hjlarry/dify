package transport

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) authorOp(kind string, fn action) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
		if kind != "dsl" && c.App.Mode != "workflow" && c.App.Mode != "advanced-chat" {
			httpserver.OpenModeMismatch(w)
			return
		}
		scope, err := a.Service.OpenSettingScope(r.Context(), c, kind, r.Method != http.MethodGet)
		if err == nil {
			err = fn(w, r, scope)
		}
		var rejected *identity.Rejection
		switch {
		case err == nil:
			return
		case errors.Is(err, domain.ErrNoVersion):
			httpserver.WriteError(w, 404, "version_not_found", "No version with this id exists for this app.")
		case errors.Is(err, domain.ErrRestoreDraft):
			httpserver.WriteError(w, 400, "version_not_restorable", "Only a published version can be restored.")
		case errors.Is(err, domain.ErrNoDraft):
			httpserver.WriteError(w, 404, "draft_not_found", "This app has no draft.")
		case errors.Is(err, domain.ErrMaskedSecret):
			httpserver.WriteError(w, 400, "secret_mask_unknown_id", "The value is the masked secret placeholder, but env_id is not an existing secret.")
		case errors.As(err, &rejected) && rejected.Code == "invalid_param":
			httpserver.WriteError(w, 400, "bad_request", rejected.Message)
		default:
			fail(w, err)
		}
	}
}

func (a API) openEnvironment(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	id := r.PathValue("env_id")
	patch := domain.PatchVariables{Strict: true}
	switch r.Method {
	case http.MethodGet:
		vars, err := a.Service.Apps.DraftEnvironment(r.Context(), scope)
		if err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, domain.View{"data": vars})
		return nil
	case http.MethodDelete:
		patch.Deleted = []string{id}
	case http.MethodPut:
		b, ok := httpserver.ReadOpenBody(w, r, "EnvVariableSetPayload", bodyLimit)
		if !ok {
			return nil
		}
		name := b.String("name", true, 0)
		typ, present := b.Take("value_type", true)
		if present && typ != "string" && typ != "number" && typ != "secret" {
			b.Reject("value_type", "enum", "Input should be 'string', 'number' or 'secret'")
		}
		value, _ := b.Take("value", true)
		description := b.StringDefault("description", "", 0)
		if !b.Valid(w) {
			return nil
		}
		if flag, ok := value.(bool); ok && typ == "number" {
			// The reference factory accepts a boolean as a Python integer.
			value = json.Number("0")
			if flag {
				value = json.Number("1")
			}
		}
		patch.Upserts = []domain.Variable{{ID: id, Name: *name, Type: typ.(string), Value: value, Description: description}}
	}
	if err := a.Service.Apps.EditDraft(r.Context(), scope, domain.DraftEdit{Environment: &patch}); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
	return nil
}

func (a API) openVersions(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	b := httpserver.OpenQuery(r)
	f := domain.Selection{Page: b.QueryInt("page", 1, 1, math.MaxInt), Limit: b.QueryInt("limit", 20, 1, 100), NamedOnly: b.BoolDefault("named_only", false)}
	if !b.ValidFields(w) {
		return nil
	}
	items, err := a.Service.Apps.PublishedVersions(r.Context(), scope, f)
	if err != nil {
		return err
	}
	more := len(items) > f.Limit
	hints := []domain.View{}
	if more {
		items = items[:f.Limit]
		next := domain.View{"app_id": scope.App, "page": f.Page + 1, "limit": f.Limit, "named_only": f.NamedOnly}
		hints = append(hints, domain.View{"summary": "Next page", "op": "get.console_app.version", "input": next, "form": nil})
	}
	httpserver.WriteJSON(w, 200, domain.View{"data": items, "hints": hints, "page": f.Page, "limit": f.Limit, "has_more": more})
	return nil
}

func (a API) openPublish(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	body, ok := httpserver.ReadOpenBody(w, r, "PublishPayload", bodyLimit)
	if !ok {
		return nil
	}
	name := body.StringDefault("marked_name", "", 20)
	comment := body.StringDefault("marked_comment", "", 100)
	if !body.Valid(w) {
		return nil
	}
	change, err := a.Service.Publish(r.Context(), scope, domain.Mark{Name: &name, Comment: &comment})
	var credentials *domain.EndUserPublishError
	var limit *domain.TriggerLimit
	switch {
	case errors.Is(err, domain.ErrNoDraft):
		return identity.Reject(400, "bad_request", "No valid workflow found.")
	case errors.As(err, &credentials):
		code := "end_user_auth_in_workflow_tool"
		hint := "Switch those tool nodes to workspace credentials, or stop exposing this app as a workflow tool."
		if credentials.Trigger {
			code = "end_user_auth_in_trigger_workflow"
			hint = "Switch those tool nodes to workspace credentials, or drop the trigger before publishing."
		}
		httpserver.WriteJSON(w, 400, domain.View{"status": 400, "code": code, "message": credentials.Error(), "hint": hint})
		return nil
	case errors.As(err, &limit):
		return identity.Reject(400, "bad_request", fmt.Sprintf("Trigger node count (%d) exceeds the limit (2) for your subscription plan. Please upgrade your plan or reduce the number of trigger nodes.", limit.Count))
	case err != nil:
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"version_id": change.ID, "created_at": change.Created, "warning": change.Warning})
	return nil
}

func (a API) openRestore(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	id, err := uuid.Parse(r.PathValue("version_id"))
	if err != nil {
		return domain.ErrNoVersion
	}
	change, err := a.Service.Apps.Restore(r.Context(), scope, id.String())
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success", "draft_hash": change.DraftHash})
	return nil
}

func (a API) openReleaseCheck(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	snapshot, err := a.Service.Apps.ReleaseSnapshot(r.Context(), scope)
	if err != nil {
		return err
	}
	issues, err := a.Service.WorkflowIssues(r.Context(), scope, snapshot.Mode, snapshot.Draft)
	if err != nil {
		return err
	}
	hints := []domain.View{}
	valid := len(issues) == 0
	detail := "No issues"
	if !valid {
		detail = fmt.Sprintf("%d issue(s)", len(issues))
		hints = append(hints, domain.View{"summary": "Export the draft, fix each issue by its loc, then check and import", "op": "export.console_app.dsl", "input": domain.View{"app_id": scope.App}, "form": nil})
	}
	test := "The last draft test passed on this draft"
	if !snapshot.Tested {
		test = "No passing draft test on the current draft"
		hints = append(hints, draftTestHint(snapshot.Mode, scope.App, "Run the draft on the acceptance cases"))
	}
	httpserver.WriteJSON(w, 200, domain.View{
		"ready": valid && snapshot.Tested,
		"checks": []domain.View{
			{"name": "draft_valid", "passed": valid, "detail": detail},
			{"name": "tested", "passed": snapshot.Tested, "detail": test},
		},
		"state":   domain.View{"service_api_enabled": snapshot.ServiceAPI, "webapp_enabled": snapshot.WebApp},
		"changes": snapshot.Draft.ChangesSince(snapshot.Published),
		"issues":  issues, "hints": hints,
	})
	return nil
}

func draftTestHint(mode, app, summary string) domain.View {
	op := "test.console_app.workflow"
	input := domain.View{"app_id": app}
	if mode == "advanced-chat" {
		op = "test.console_app.advanced_chat"
		input["query"] = nil
	}
	return domain.View{"summary": summary, "op": op, "input": input, "form": nil}
}
