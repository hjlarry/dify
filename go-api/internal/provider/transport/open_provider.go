package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

// Only pass through the public fields of a plugin form. Defaults and
// implementation-specific fields are never part of an OpenAPI credential.
func credentialForm(schema object, lang string) []object {
	fields, _ := schema["credential_form_schemas"].([]any)
	return credentialFields(fields, lang)
}

func credentialFields(fields []any, lang string) []object {
	form := make([]object, 0, len(fields))
	for _, v := range fields {
		f, ok := v.(object)
		if !ok {
			continue
		}
		var options []string
		values, _ := f["options"].([]any)
		for _, v := range values {
			o, _ := v.(object)
			if value, ok := o["value"].(string); ok {
				options = append(options, value)
			}
		}
		rules := []object{}
		conditions, _ := f["show_on"].([]any)
		for _, v := range conditions {
			if rule, ok := v.(object); ok {
				rules = append(rules, object{"variable": rule["variable"], "value": rule["value"]})
			}
		}
		name, _ := f["variable"].(string)
		if name == "" {
			name, _ = f["name"].(string)
		}
		form = append(form, object{"name": name, "type": f["type"], "required": f["required"] == true, "options": options,
			"label": localized(f["label"], lang), "placeholder": localized(f["placeholder"], lang), "show_on": rules})
	}
	return form
}

func credentialRef(cred domain.Credential) object {
	if cred.ID == "" {
		return nil
	}
	return object{"id": cred.ID, "name": cred.Name}
}

func (a API) modelWorkspace(r *http.Request, sc domain.Scope) (usecase.Workspace, domain.Provider, error) {
	id, err := domain.ParseID(r.PathValue("provider"))
	if err != nil {
		return usecase.Workspace{}, domain.Provider{}, domain.ErrMissing
	}
	ws, err := a.Service.Workspace(r.Context(), sc)
	if err != nil {
		return ws, domain.Provider{}, err
	}
	p, err := domain.Find(ws.Providers, id)
	return ws, p, err
}

func (a API) openProvider(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ws, p, err := a.modelWorkspace(r, sc)
	if err != nil {
		return err
	}
	lang, err := a.language(r, sc)
	if err != nil {
		return err
	}
	base := domain.Target{Provider: p.ID}
	current, configured := ws.Config.Active(base)
	credentials := []object{}
	for _, cred := range ws.Config.Saved[base] {
		credentials = append(credentials, credentialRef(cred))
	}
	custom := []object{}
	for _, key := range ws.CustomTargets(p.ID) {
		if _, exists := ws.Config.Custom[key]; !exists {
			continue
		}
		cred, active := ws.Config.Active(key)
		configured = configured || active
		custom = append(custom, object{"model": key.Model, "model_type": key.Type, "active_credential": credentialRef(cred)})
	}
	schema, _ := p.Declaration["provider_credential_schema"].(object)
	form := credentialForm(schema, lang)
	var modelForm []object
	if modelSchema, ok := p.Declaration["model_credential_schema"].(object); ok {
		modelForm = credentialForm(modelSchema, lang)
	}
	hints := []object{}
	name := r.PathValue("provider")
	if !configured && len(form) > 0 {
		hints = append(hints, object{"op": "create.model_provider.credential", "summary": "Ask the user for these values, then save them", "form": form, "input": object{"workspace_id": sc.Tenant, "provider": name, "credentials": nil}})
	}
	hints = append(hints, object{"op": "get.model", "summary": "List its models", "form": nil, "input": object{"workspace_id": sc.Tenant, "provider": name}})
	httpserver.WriteJSON(w, 200, object{
		"provider": p.ID.String(), "label": localized(p.Declaration["label"], lang), "model_types": p.Declaration["supported_model_types"],
		"configured": configured, "active_credential": credentialRef(current), "credentials": credentials, "credential_form": form,
		"custom_model_form": modelForm, "custom_models": custom, "hints": hints,
	})
	return nil
}
