package transport

import (
	"errors"
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

type input struct {
	Model     string             `json:"model"`
	Type      string             `json:"model_type"`
	From      string             `json:"config_from"`
	Name      string             `json:"name"`
	ID        string             `json:"credential_id"`
	Values    domain.Credentials `json:"credentials"`
	Preferred string             `json:"preferred_provider_type"`
}

var routes = map[string]string{
	"GET models": "", "GET models/parameter-rules": "",
	"POST models": "plugin_model_config", "DELETE models": "plugin_model_config",
	"PATCH models/enable": "plugin_model_config", "PATCH models/disable": "plugin_model_config",
	"GET credentials": "credential_manage", "POST credentials": "credential_create", "PUT credentials": "credential_manage", "DELETE credentials": "credential_manage",
	"POST credentials/switch": "credential_use", "POST preferred-provider-type": "credential_use", "POST credentials/validate": "",
}

// Provider names in the web client can be either one path component or
// org/plugin/provider. Match the fixed operation suffix before parsing the id.
func (a API) provider(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	path := r.PathValue("path")
	if name, ok := strings.CutSuffix(path, "/checkout-url"); ok && r.Method == http.MethodGet {
		link, err := a.Service.Auth.ModelProviderPaymentLink(r.Context(), name)
		w.Header().Set("Cache-Control", "no-store")
		if err == nil {
			httpserver.WriteJSON(w, 200, object{"payment_link": link})
		}
		return err
	}
	var id domain.ID
	var suffix, scene string
	var custom, found bool
	for _, n := range []int{3, 1} {
		parts := strings.SplitN(path, "/", n+1)
		if len(parts) != n+1 {
			continue
		}
		op := parts[n]
		model := strings.HasPrefix(op, "models/credentials")
		if model {
			op = strings.TrimPrefix(op, "models/")
		}
		role, ok := routes[r.Method+" "+op]
		if !ok {
			continue
		}
		parsed, err := domain.ParseID(strings.Join(parts[:n], "/"))
		if err != nil {
			return err
		}
		id, suffix, scene, custom, found = parsed, op, role, model, true
		break
	}
	if !found {
		return domain.ErrMissing
	}
	if _, err := a.Service.Authorize(r.Context(), scene); err != nil {
		return err
	}
	var in input
	// As in 1.21.1, DELETE reads a nonempty query before considering a JSON body.
	if q := r.URL.Query(); r.Method == "GET" || r.Method == "DELETE" && len(q) > 0 {
		in.Model, in.Type, in.From, in.ID = q.Get("model"), q.Get("model_type"), q.Get("config_from"), q.Get("credential_id")
	} else if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	t := domain.Target{Provider: id}
	if custom || suffix == "models" && r.Method != "GET" || suffix == "models/disable" || suffix == "models/enable" {
		if in.Model == "" || !domain.ValidType(in.Type) {
			return domain.ErrInvalid
		}
		t.Model, t.Type = in.Model, in.Type
	}
	ctx := r.Context()
	ws, err := a.Service.Workspace(ctx, scope)
	if err != nil {
		return err
	}
	provider, err := ws.Provider(t)
	if err != nil {
		return err
	}
	switch suffix {
	case "models":
		if r.Method == "GET" {
			rows, err := a.Service.Models(ctx, ws, provider, "")
			if err != nil {
				return err
			}
			httpserver.WriteJSON(w, 200, object{"data": rows})
			return nil
		}
		action := domain.AddModel
		if r.Method == "DELETE" {
			action = domain.RemoveModel
		}
		if _, err := a.Service.Store.Edit(ctx, scope, domain.Edit{Target: t, Action: action, ID: in.ID}); err != nil {
			return err
		}
		if r.Method == "DELETE" {
			w.WriteHeader(204)
			return nil
		}
	case "models/parameter-rules":
		if in.Model == "" {
			return domain.ErrInvalid
		}
		rules := any([]any{})
		for _, m := range provider.Models() {
			if m["model"] == in.Model && m["model_type"] == "llm" && m["parameter_rules"] != nil {
				rules = m["parameter_rules"]
			}
		}
		model := domain.Target{Provider: id, Model: in.Model, Type: "llm"}
		if _, ok := ws.Config.Active(model); ok {
			resolved, err := a.Service.Resolve(ctx, scope, model)
			if err != nil {
				return err
			}
			schema, err := a.Service.Daemon.Schema(ctx, resolved)
			if err != nil {
				return err
			}
			if schema["parameter_rules"] != nil {
				rules = schema["parameter_rules"]
			}
		}
		httpserver.WriteJSON(w, 200, object{"data": rules})
		return nil
	case "models/enable", "models/disable":
		if err = a.Service.Store.SetEnabled(ctx, scope, t, suffix == "models/enable"); err != nil {
			return err
		}
	case "preferred-provider-type":
		if err = a.Service.Store.Prefer(ctx, scope, id, in.Preferred); err != nil {
			return err
		}
	default:
		return a.credential(w, r, ws, t, suffix, in)
	}
	success(w, 200)
	return nil
}

func (a API) credential(w http.ResponseWriter, r *http.Request, ws usecase.Workspace, t domain.Target, suffix string, in input) error {
	ctx := r.Context()
	if r.Method == "GET" {
		target := t
		if in.From == "predefined-model" {
			target = domain.Target{Provider: t.Provider}
		}
		fields, err := a.Service.Masked(ctx, ws, target, in.ID)
		if err != nil {
			return err
		}
		resp := object{"credentials": fields}
		if t.Model != "" {
			if fields == nil {
				resp["credentials"] = object{}
			}
			active, _ := ws.Config.Active(target)
			resp["available_credentials"] = append([]domain.Credential{}, ws.Config.Saved[target]...)
			// Required by the 1.21.1 model credential response, including on first setup.
			resp["load_balancing"] = object{"enabled": false, "configs": []object{}}
			resp["current_credential_id"], resp["current_credential_name"] = nil, nil
			if active.ID != "" {
				resp["current_credential_id"], resp["current_credential_name"] = active.ID, active.Name
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		httpserver.WriteJSON(w, 200, resp)
		return nil
	}
	e := domain.Edit{Target: t, ID: in.ID, Name: in.Name, Action: domain.Create}
	validate := suffix == "credentials/validate"
	switch {
	case suffix == "credentials/switch":
		e.Action = domain.Activate
	case r.Method == "PUT":
		e.Action = domain.Update
	case r.Method == "DELETE":
		e.Action = domain.Remove
	}
	if e.Action == domain.Create && !validate && in.ID != "" || e.Action != domain.Create && in.ID == "" {
		return domain.ErrInvalid
	}
	if (e.Action == domain.Create || e.Action == domain.Update) && in.Values == nil {
		return domain.ErrInvalid
	}
	// Validation-only calls are available to editors. They cannot use an
	// arbitrary credential id as a way to resolve a stored secret.
	if validate {
		e.ID = ""
	}
	_, err := a.Service.Credential(ctx, ws, e, in.Values, validate)
	if validate && (errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrInvalid)) {
		httpserver.WriteJSON(w, 200, object{"result": "error", "error": "Provider credential validation failed."})
		return nil
	}
	if err != nil {
		return err
	}
	switch {
	case validate:
		httpserver.WriteJSON(w, 200, object{"result": "success", "error": nil})
	case e.Action == domain.Remove:
		w.WriteHeader(204)
	case e.Action == domain.Create:
		success(w, 201)
	default:
		success(w, 200)
	}
	return nil
}
