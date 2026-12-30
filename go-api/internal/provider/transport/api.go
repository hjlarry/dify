package transport

import (
	"context"
	"errors"
	"net/http"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

const prefix = "/console/api/workspaces/current/"
const bodyLimit = 2 << 20

type API struct {
	Service  *usecase.Service
	Required func(http.HandlerFunc) http.HandlerFunc
}

type object = domain.Object
type action func(http.ResponseWriter, *http.Request, domain.Scope) error

func failure(w http.ResponseWriter, err error) {
	var rejection *identity.Rejection
	var pe *domain.PluginError
	switch {
	case errors.As(err, &rejection):
		httpserver.WriteError(w, rejection.Status, rejection.Code, rejection.Message)
	case errors.Is(err, domain.ErrValidation):
		httpserver.WriteError(w, 400, "invalid_param", "Provider credential validation failed.")
	case errors.Is(err, domain.ErrPluginIdentity):
		httpserver.WriteError(w, 400, "invalid_param", "Invalid provider.")
	case errors.Is(err, domain.ErrCredentials):
		httpserver.WriteError(w, 400, "provider_not_initialize", "Provider credentials are unavailable.")
	case errors.As(err, &pe), errors.Is(err, domain.ErrDaemon), errors.Is(err, domain.ErrProtocol):
		httpserver.WriteError(w, 502, "plugin_daemon_error", "Plugin daemon request failed.")
	case !errors.Is(err, context.Canceled):
		httpserver.WriteError(w, 503, "service_unavailable", "Service temporarily unavailable.")
	}
}

func (a API) handle(mux *http.ServeMux, method, path, scene string, fn action) {
	mux.HandleFunc(method+" "+prefix+path, a.protected(scene, fn))
}
func (a API) protected(scene string, fn action) http.HandlerFunc {
	return a.Required(func(w http.ResponseWriter, r *http.Request) {
		sc, err := a.Service.Authorize(r.Context(), scene)
		if err == nil {
			err = fn(w, r, sc)
		}
		if err != nil {
			failure(w, err)
		}
	})
}

func (a API) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /console/api/trial-models", a.protected("", func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		models, err := a.Service.TrialModels(r.Context(), s.Tenant)
		if err == nil {
			httpserver.WriteJSON(w, http.StatusOK, object{"trial_models": models})
		}
		return err
	}))
	a.plugins(mux)
	a.registerBundledIcons(mux)
	a.handle(mux, "GET", "tool-labels", "", a.toolLabels)
	a.handle(mux, "GET", "tool-providers", "", a.toolProviders)
	a.registerEndpoints(mux)
	a.registerTriggerDrafts(mux)
	a.registerOAuthClients(mux)
	a.registerPublishedTools(mux)
	a.registerMCP(mux)
	a.registerAPITools(mux)
	mux.HandleFunc("GET /console/api/workspaces/{tenant}/model-providers/{iconPath...}", a.modelIcon)
	mux.HandleFunc("GET "+prefix+"plugin/icon", a.pluginIcon)
	a.handle(mux, "GET", "plugin/asset", "", a.pluginAsset)
	a.handle(mux, "GET", "tools/builtin", "", a.builtinTools)
	for _, kind := range []string{"api", "workflow", "mcp"} {
		a.handle(mux, "GET", "tools/"+kind, "", func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
			list, err := a.Service.StoredTools(r.Context(), s, kind, true)
			return pluginReply(w, "", list, err)
		})
	}
	a.handle(mux, "GET", "agent-providers", "", a.agents)
	a.handle(mux, "GET", "agent-provider/{agent...}", "", a.agents)
	a.handle(mux, "GET", "triggers", "", a.triggers)
	a.handle(mux, "GET", "trigger-provider/{trigger...}", "", a.triggers)
	a.handle(mux, "GET", "tool-provider/builtin/{toolPath...}", "", a.tool)
	a.handle(mux, "POST", "tool-provider/builtin/{toolPath...}", "", a.tool)
	a.handle(mux, "GET", "model-providers", "", a.providers)
	a.handle(mux, "GET", "model-providers/summary", "", a.providers)
	a.handle(mux, "GET", "model-providers/credits", "", a.credits)
	a.handle(mux, "GET", "default-model", "", a.defaults)
	a.handle(mux, "POST", "default-model", "plugin_model_config", a.defaults)
	a.handle(mux, "GET", "models/model-types/{type}", "", a.available)
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		a.handle(mux, method, "model-providers/{path...}", "", a.provider)
	}
}

func success(w http.ResponseWriter, status int) {
	httpserver.WriteJSON(w, status, object{"result": "success"})
}

func (a API) providers(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	typ := r.URL.Query().Get("model_type")
	if typ != "" && !domain.ValidType(typ) {
		return domain.ErrInvalid
	}
	ws, err := a.Service.Workspace(r.Context(), s)
	if err != nil {
		return err
	}
	summary := strings.HasSuffix(r.URL.Path, "/summary")
	response := object{"data": ws.List(typ, summary)}
	if summary {
		rows, err := a.Service.Daemon.ModelInstallations(r.Context(), s.Tenant)
		if err != nil {
			return err
		}
		plugins := object{}
		for _, it := range rows {
			plugins[it.Plugin] = object{"installation_id": it.InstallationID, "plugin_id": it.Plugin, "plugin_unique_identifier": it.Identifier, "runtime_type": it.Runtime, "source": it.Source, "version": it.Version}
		}
		response["plugins"] = plugins
	}
	httpserver.WriteJSON(w, 200, response)
	return nil
}

func (a API) defaults(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	ctx := r.Context()
	if r.Method == "GET" {
		typ := r.URL.Query().Get("model_type")
		if !domain.ValidType(typ) {
			return domain.ErrInvalid
		}
		state, err := a.Service.Store.Read(ctx, s)
		if err != nil {
			return err
		}
		ws := usecase.Workspace{Scope: s, Config: state, ConsoleURL: strings.TrimRight(a.Service.Auth.Config.ConsoleAPIURL, "/")}
		if _, ok := state.Defaults[typ]; ok {
			// Preserve the saved choice if the daemon is temporarily unavailable.
			ws.Providers, _ = a.Service.Daemon.Providers(ctx, s.Tenant)
		}
		httpserver.WriteJSON(w, 200, object{"data": ws.DefaultView(typ)})
		return nil
	}
	var in struct {
		Settings []struct {
			Provider *string `json:"provider"`
			Model    *string `json:"model"`
			Type     string  `json:"model_type"`
		} `json:"model_settings"`
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	if in.Settings == nil {
		return domain.ErrInvalid
	}
	targets := []domain.Target{}
	for _, x := range in.Settings {
		if !domain.ValidType(x.Type) {
			return domain.ErrInvalid
		}
		if x.Provider == nil || x.Model == nil {
			continue
		}
		id, err := domain.ParseID(*x.Provider)
		if err != nil {
			return err
		}
		targets = append(targets, domain.Target{Provider: id, Model: *x.Model, Type: x.Type})
	}
	ws, err := a.Service.Workspace(ctx, s)
	if err != nil {
		return err
	}
	if err = a.Service.SetDefaults(ctx, ws, targets); err != nil {
		return err
	}
	success(w, 200)
	return nil
}

func (a API) available(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	rows, err := a.Service.AvailableModels(r.Context(), s, r.PathValue("type"))
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, object{"data": rows})
	return nil
}

func (a API) credits(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	resp := object{"pool_type": nil, "quota_limit": nil, "quota_used": nil, "remaining_credits": nil, "is_unlimited": false, "is_exhausted": false, "exhausted_at": nil, "next_credit_reset_date": nil}
	if a.Service.Auth.Config.BillingEnabled {
		port := a.Service.Auth.SaaS
		sub, err := port.Subscription(r.Context(), s.Tenant, false)
		if err != nil {
			return err
		}
		bucket := sub.CreditBucket()
		b, err := port.Balance(r.Context(), s.Tenant, bucket)
		if err != nil {
			return err
		}
		resp["pool_type"], resp["quota_limit"], resp["quota_used"], resp["remaining_credits"] = bucket, b.Quota, b.Usage, b.Remaining()
		resp["is_unlimited"], resp["is_exhausted"] = b.Quota == -1, b.Remaining() == 0
		if b.ExhaustedAt > 0 {
			resp["exhausted_at"] = b.ExhaustedAt
		}
		if sub.NextCreditResetDate > 0 {
			resp["next_credit_reset_date"] = sub.NextCreditResetDate
		}
	}
	httpserver.WriteJSON(w, 200, resp)
	return nil
}
