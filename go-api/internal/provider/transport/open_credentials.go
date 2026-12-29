package transport

import (
	"errors"
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func modelRef(b *httpserver.OpenBody, t *domain.Target) {
	if m := b.String("model", true, 255); m != nil {
		t.Model = *m
	}
	if raw, ok := b.Take("model_type", true); ok {
		t.Type, _ = raw.(string)
		if !domain.ValidType(t.Type) {
			b.Reject("model_type", "enum", modelTypeMessage)
		}
	}
}

func credentialValues(b *httpserver.OpenBody) domain.Credentials {
	raw, ok := b.Take("credentials", true)
	if !ok {
		return nil
	}
	values, ok := raw.(object)
	if !ok {
		b.Reject("credentials", "dict_type", "Input should be a valid dictionary")
	}
	return values
}

func openEdit(w http.ResponseWriter, r *http.Request, custom bool, op domain.Operation) (domain.Edit, domain.Credentials, bool) {
	e := domain.Edit{Action: op, ID: r.PathValue("credential_id")}
	var b *httpserver.OpenBody
	switch {
	case op == domain.Remove || op == domain.RemoveModel:
		if !custom {
			return e, nil, true
		}
		b = httpserver.OpenQuery(r)
	case op == domain.Activate && !custom:
		return e, nil, true
	default:
		model := "ModelRef"
		if op != domain.Activate {
			model = "ProviderCredential"
			if custom {
				model = "ModelCredential"
			}
			if op == domain.Create {
				model += "CreatePayload"
			} else {
				model += "UpdatePayload"
			}
		}
		var ok bool
		b, ok = httpserver.ReadOpenBody(w, r, model, bodyLimit)
		if !ok {
			return e, nil, false
		}
	}
	if custom {
		modelRef(b, &e.Target)
	}
	var values domain.Credentials
	if op == domain.Create || op == domain.Update {
		values = credentialValues(b)
		if v := b.String("name", false, 255); v != nil {
			e.Name = *v
		}
	}
	return e, values, b.Valid(w)
}

func noCredential(w http.ResponseWriter) {
	httpserver.WriteJSON(w, 404, object{"code": "credential_not_found", "message": "No credential with this id for this provider that you can see.", "status": 404, "hint": "List them with the describe op of the provider."})
}

func (a API) openCredential(custom bool, op domain.Operation) action {
	return func(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
		e, values, ok := openEdit(w, r, custom, op)
		if !ok {
			return nil
		}
		ws, p, err := a.modelWorkspace(r, scope)
		if err != nil {
			return err
		}
		e.Target.Provider = p.ID
		if op == domain.RemoveModel {
			if _, exists := ws.Config.Custom[e.Target]; !exists {
				httpserver.WriteJSON(w, 404, object{"code": "model_not_found", "message": "No custom model with this name and type for this provider.", "status": 404, "hint": "Custom models are listed under custom_models of describe.model_provider."})
				return nil
			}
		} else if op != domain.Create {
			if _, visible := ws.Config.Credential(e.Target, e.ID); !visible {
				noCredential(w)
				return nil
			}
		}
		id, err := a.Service.Credential(r.Context(), ws, e, values, false)
		switch {
		case errors.Is(err, domain.ErrCredentialMissing):
			noCredential(w)
			return nil
		case errors.Is(err, domain.ErrValidation):
			return identity.Reject(422, "credential_invalid", "The provider rejected these credentials; nothing was saved.")
		case errors.Is(err, domain.ErrInvalid), errors.Is(err, domain.ErrMissing):
			return identity.Reject(400, "bad_request", "Invalid provider parameters.")
		case err != nil:
			return err
		}
		if op == domain.Remove || op == domain.RemoveModel {
			success(w, 200)
			return nil
		}
		state, err := a.Service.Store.Read(r.Context(), scope)
		if err != nil {
			return err
		}
		status := 200
		if op == domain.Create {
			status = 201
		}
		httpserver.WriteJSON(w, status, credentialResult(scope.Tenant, state, e.Target, id))
		return nil
	}
}

func credentialResult(tenant string, state domain.Configuration, t domain.Target, id string) object {
	current, _ := state.Active(t)
	active := current.ID == id
	saved, ok := state.Credential(t, id)
	var name any
	if ok {
		name = saved.Name
	}
	hints := []object{}
	input := object{"workspace_id": tenant, "provider": t.Provider.String()}
	if active && t.Model == "" {
		hints = append(hints, object{"op": "get.model", "summary": "Pick a model for your nodes", "form": nil, "input": input})
	} else if !active && current.ID != "" {
		op, summary := "set.model_provider.credential", "Another credential is active; replace its values to use these"
		input["credential_id"], input["credentials"] = current.ID, nil
		if t.Model != "" {
			op, summary = "set.model.credential", "Another credential is active for the model; replace its values to use these"
			input["model"], input["model_type"] = t.Model, t.Type
		}
		hints = append(hints, object{"op": op, "summary": summary, "form": nil, "input": input})
	}
	return object{"id": id, "name": name, "active": active, "hints": hints}
}
