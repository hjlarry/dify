package transport

import (
	"errors"
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) openToolProvider(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	name := r.PathValue("provider")
	p, local := domain.BundledProvider(name)
	var rows []domain.ToolCredential
	if !local {
		id, err := domain.ToolID(name)
		if err != nil {
			return domain.ErrMissing
		}
		p, err = a.Service.Daemon.ToolProvider(ctx, sc.Tenant, id)
		if err != nil {
			return err
		}
		rows, err = a.Service.Store.ToolCredentials(ctx, sc, id, "")
		if err != nil {
			return err
		}
	}
	lang, err := a.language(r, sc)
	if err != nil {
		return err
	}
	credentials := []object{}
	var current object
	for _, row := range rows {
		ref := object{"id": row.ID, "name": row.Name}
		credentials = append(credentials, ref)
		if row.Default {
			current = ref
		}
	}
	types := toolCredentialTypes(p)
	configured := len(types) == 0 || len(rows) > 0
	form := credentialFields(p.Schema("api-key"), lang)
	hints := []object{}
	if !configured && len(form) > 0 {
		hints = append(hints, object{"summary": "Ask the user for these values, then save them", "op": "create.tool_provider.credential", "form": form, "input": object{"workspace_id": sc.Tenant, "provider": name, "credentials": nil}})
	}
	hints = append(hints, object{"op": "get.tool", "summary": "List its tools", "form": nil, "input": object{"workspace_id": sc.Tenant, "provider": name}})
	meta, _ := p.Declaration["identity"].(object)
	httpserver.WriteJSON(w, 200, object{"provider": name, "label": localized(meta["label"], lang), "configured": configured, "credential_types": types, "credential_form": form, "credentials": credentials, "default_credential": current, "hints": hints})
	return nil
}

func (a API) openToolCredential(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	edit := domain.Edit{ID: r.PathValue("credential_id")}
	var values domain.Credentials
	if r.Method == http.MethodDelete {
		edit.Action = domain.Remove
	} else {
		model := "ToolCredentialCreatePayload"
		edit.Action = domain.Create
		if r.Method == http.MethodPatch {
			model = "ToolCredentialUpdatePayload"
			edit.Action = domain.Update
		}
		b, ok := httpserver.ReadOpenBody(w, r, model, bodyLimit)
		if !ok {
			return nil
		}
		values = credentialValues(b)
		if name := b.String("name", false, 30); name != nil {
			edit.Name = *name
		}
		if !b.Valid(w) {
			return nil
		}
	}
	if domain.IsBundled(r.PathValue("provider")) {
		if edit.Action == domain.Create {
			oauthOnly(w)
		} else {
			noCredential(w)
		}
		return nil
	}
	id, err := domain.ToolID(r.PathValue("provider"))
	if err != nil {
		return domain.ErrMissing
	}
	edit.Target.Provider = id
	if edit.Action != domain.Create {
		rows, err := a.Service.Store.ToolCredentials(ctx, sc, id, edit.ID)
		if errors.Is(err, domain.ErrInvalid) || err == nil && len(rows) != 1 {
			noCredential(w)
			return nil
		}
		if err != nil {
			return err
		}
		if edit.Action == domain.Update && rows[0].Kind != "api-key" {
			oauthOnly(w)
			return nil
		}
	}
	saved, err := a.Service.SaveTool(ctx, sc, edit, "", values)
	switch {
	case errors.Is(err, domain.ErrCredentialMissing):
		noCredential(w)
		return nil
	case errors.Is(err, domain.ErrCredentials):
		oauthOnly(w)
		return nil
	case errors.Is(err, domain.ErrValidation), errors.Is(err, domain.ErrInvalid):
		return identity.Reject(400, "bad_request", "Invalid tool credentials.")
	case err != nil:
		return err
	}
	if edit.Action == domain.Remove {
		success(w, 200)
		return nil
	}
	rows, err := a.Service.Store.ToolCredentials(ctx, sc, id, saved)
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		noCredential(w)
		return nil
	}
	status := 200
	if edit.Action == domain.Create {
		status = 201
	}
	httpserver.WriteJSON(w, status, object{"id": saved, "name": rows[0].Name, "active": rows[0].Default, "hints": []object{}})
	return nil
}

func oauthOnly(w http.ResponseWriter) {
	httpserver.WriteJSON(w, 400, object{"status": 400, "code": "credential_oauth_only", "message": "This provider uses OAuth.", "hint": "Ask the user to authorize it in the console."})
}
