package transport

import (
	"net/http"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) registerTriggerDrafts(mux *http.ServeMux) {
	a.handle(mux, "POST", "trigger-provider/{key}/subscriptions/delete", "plugin_preferences", a.deleteTrigger)
	a.handle(mux, "POST", "trigger-provider/{key}/subscriptions/update", "", a.updateTrigger)
	for _, provider := range []string{"{provider}", "{author}/{plugin}/{provider}"} {
		base := "trigger-provider/" + provider + "/subscriptions/"
		for route, op := range map[string]string{
			"builder/create": "create", "builder/build/{key}": "build", "builder/update/{key}": "update", "builder/verify-and-update/{key}": "verify", "verify/{key}": "saved",
		} {
			a.handle(mux, "POST", base+route, "", a.triggerChange(op))
		}
	}
}

func pathProvider(r *http.Request) string {
	raw := r.PathValue("provider")
	if org := r.PathValue("author"); org != "" {
		raw = org + "/" + r.PathValue("plugin") + "/" + raw
	}
	return raw
}
func triggerID(r *http.Request) (domain.ID, error) {
	return domain.ParseID(pathProvider(r))
}

func (a API) triggerChange(op string) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		ctx := r.Context()
		scene := "plugin_preferences"
		if op == "update" || op == "verify" {
			scene = "credential_manage"
		}
		if _, err := a.Service.AuthorizeTriggerEditor(ctx, scene); err != nil {
			return err
		}
		id, err := triggerID(r)
		if err != nil {
			return err
		}
		if op == "create" {
			var body struct {
				Kind string `json:"credential_type"`
			}
			if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
				return nil
			}
			view, err := a.Service.CreateTriggerDraft(ctx, sc, id, body.Kind)
			return pluginReply(w, "subscription_builder", view, err)
		}
		key := r.PathValue("key")
		var edit domain.TriggerPatch
		if !httpserver.DecodeJSON(w, r, &edit, bodyLimit) {
			return nil
		}
		switch op {
		case "saved":
			if edit.Credentials == nil {
				httpserver.MissingFields(w, "credentials")
				return nil
			}
			err := a.Service.VerifyTriggerSubscription(ctx, sc, id, key, edit.Credentials)
			return pluginReply(w, "verified", true, err)
		case "verify":
			edit = domain.TriggerPatch{Credentials: edit.Credentials}
		case "update", "build":
			if edit.Empty() {
				return identity.Reject(422, "unprocessable_entity", "At least one of name, credentials, parameters, or properties must be provided")
			}
			if op == "build" {
				edit.Credentials = nil
				err := a.Service.BuildTrigger(ctx, sc, id, key, edit)
				return pluginReply(w, "result", "success", err)
			}
		}
		out, err := a.Service.EditTriggerDraft(ctx, sc, id, key, edit, op == "verify")
		return pluginReply(w, "", out, err)
	}
}

func (a API) readTriggerDraft(w http.ResponseWriter, r *http.Request, sc domain.Scope, raw, key string) error {
	ctx := r.Context()
	if _, err := a.Service.AuthorizeTriggerEditor(ctx, "plugin_preferences"); err != nil {
		return err
	}
	id, err := domain.ParseID(raw)
	if err != nil {
		return err
	}
	if key, ok := strings.CutPrefix(key, "logs/"); ok {
		logs, err := a.Service.Store.TriggerLogs(ctx, sc, id, key)
		return pluginReply(w, "logs", logs, err)
	}
	if strings.Contains(key, "/") {
		return domain.ErrMissing
	}
	view, err := a.Service.TriggerDraft(ctx, sc, id, key)
	return pluginReply(w, "", view, err)
}

func (a API) updateTrigger(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if _, err := a.Service.AuthorizeTriggerEditor(r.Context(), "plugin_preferences"); err != nil {
		return err
	}
	var edit domain.TriggerPatch
	if !httpserver.DecodeJSON(w, r, &edit, bodyLimit) {
		return nil
	}
	if edit.Empty() {
		return identity.Reject(422, "unprocessable_entity", "At least one of name, credentials, parameters, or properties must be provided")
	}
	err := a.Service.ChangeTrigger(r.Context(), sc, domain.ID{}, r.PathValue("key"), edit, false)
	return pluginReply(w, "result", "success", err)
}

func (a API) deleteTrigger(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	err := a.Service.ChangeTrigger(r.Context(), sc, domain.ID{}, r.PathValue("key"), domain.TriggerPatch{}, true)
	return pluginReply(w, "result", "success", err)
}
