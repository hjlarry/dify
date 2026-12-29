package transport

import (
	"errors"
	"fmt"
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) RegisterOpenAPI(handle func(string, identity.OpenPolicy, func(http.ResponseWriter, *http.Request, identity.OpenCaller))) {
	policy := identity.OpenPolicy{Personal: true, Grant: true, Workspace: true}
	handle("delete.plugin", policy, a.openPluginAction("plugin_delete", a.openUninstall))
	handle("install.plugin", policy, a.openPluginAction("plugin_install", a.openInstall))
	handle("describe.plugin.task", policy, a.openPluginAction("", a.openPluginTask))
	handle("get.plugin", policy, a.openWorkspace("", a.openPlugins))
	handle("get.marketplace.plugin", policy, a.openWorkspace("", a.openMarketplace))
	handle("get.trigger_provider", policy, a.openWorkspace("", a.openTriggers))
	handle("describe.trigger_provider", policy, a.openWorkspace("", a.openTrigger("provider")))
	handle("get.trigger_provider.subscription", policy, a.openWorkspace("", a.openTrigger("subscription")))
	handle("describe.trigger_provider.subscription", policy, a.openWorkspace("", a.openTrigger("subscription")))
	handle("create.trigger_provider.subscription", policy, a.openWorkspace("", a.openTrigger("subscription")))
	handle("create.trigger_provider.api_key_subscription", policy, a.openWorkspace("", a.openTrigger("api-key")))
	handle("set.trigger_provider.subscription", policy, a.openWorkspace("", a.openTrigger("subscription")))
	handle("delete.trigger_provider.subscription", policy, a.openWorkspace("", a.openTrigger("subscription")))
	for _, op := range []string{"create", "set", "describe", "delete", "refresh"} {
		handle(op+".mcp_provider", policy, a.openWorkspace("", a.mcp(op, true)))
	}
	handle("create.workflow_tool", policy, a.openWorkspace("tool_manage", a.publishedTool("create", true)))
	handle("describe.workflow_tool", policy, a.openWorkspace("", a.publishedTool("get", true)))
	handle("set.workflow_tool", policy, a.openWorkspace("tool_manage", a.publishedTool("update", true)))
	handle("delete.workflow_tool", policy, a.openWorkspace("tool_manage", a.publishedTool("delete", true)))
	handle("create.api_tool_provider", policy, a.openWorkspace("tool_manage", a.customAPI("add", true)))
	handle("get.api_tool_provider", policy, a.openWorkspace("", a.openAPIList))
	handle("describe.api_tool_provider", policy, a.openWorkspace("", a.customAPI("get", true)))
	handle("set.api_tool_provider", policy, a.openWorkspace("tool_manage", a.customAPI("update", true)))
	handle("delete.api_tool_provider", policy, a.openWorkspace("tool_manage", a.customAPI("delete", true)))
	handle("get.tool", policy, a.openWorkspace("", a.openToolList))
	handle("describe.tool_provider", policy, a.openWorkspace("", a.openToolProvider))
	handle("create.tool_provider.credential", policy, a.openWorkspace("credential_create", a.openToolCredential))
	handle("set.tool_provider.credential", policy, a.openWorkspace("credential_manage", a.openToolCredential))
	handle("delete.tool_provider.credential", policy, a.openWorkspace("credential_manage", a.openToolCredential))
	handle("describe.model_provider", policy, a.openWorkspace("", a.openProvider))
	for _, resource := range []string{"model_provider", "model"} {
		custom := resource == "model"
		handle("create."+resource+".credential", policy, a.openWorkspace("credential_create", a.openCredential(custom, domain.Create)))
		handle("set."+resource+".credential", policy, a.openWorkspace("credential_manage", a.openCredential(custom, domain.Update)))
		handle("activate."+resource+".credential", policy, a.openWorkspace("credential_use", a.openCredential(custom, domain.Activate)))
		handle("delete."+resource+".credential", policy, a.openWorkspace("credential_manage", a.openCredential(custom, domain.Remove)))
	}
	handle("delete.model", policy, a.openWorkspace("plugin_model_config", a.openCredential(true, domain.RemoveModel)))
	handle("describe.model.settings", policy, a.openWorkspace("plugin_model_config", a.openSettings))
	handle("set.model.settings", policy, a.openWorkspace("plugin_model_config", a.openSettings))
	handle("get.model", policy, a.openWorkspace("", a.openModels))
	handle("describe.default_model", policy, a.openWorkspace("", a.openDefault))
	handle("set.default_model", policy, a.openWorkspace("plugin_model_config", a.openDefault))
}

func (a API) openWorkspace(scene string, fn action) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
		ctx := identity.WithConsole(r.Context(), identity.ConsoleSubject{AccountID: c.Account, Workspace: *c.Workspace})
		scope, err := a.Service.Authorize(ctx, scene)
		if err == nil {
			err = fn(w, r.WithContext(ctx), scope)
		}
		if errors.Is(err, domain.ErrMissing) && r.PathValue("provider") != "" {
			httpserver.WriteJSON(w, 404, object{"code": "provider_not_found", "message": fmt.Sprintf("Provider %s does not exist.", r.PathValue("provider")), "status": 404,
				"hint": "Provider ids look like langgenius/openai/openai; get.plugin shows them under provides."})
		} else if err != nil {
			failure(w, err)
		}
	}
}

func (a API) openDefault(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	typ := r.PathValue("model_type")
	result := object{"model_type": typ, "provider": nil, "model": nil}
	if r.Method == http.MethodGet {
		if !domain.ValidType(typ) {
			return unknownType(typ)
		}
		state, err := a.Service.Store.Read(r.Context(), sc)
		if err != nil {
			return err
		}
		if t, ok := state.Defaults[typ]; ok {
			result["provider"], result["model"] = t.Provider.String(), t.Model
		}
		httpserver.WriteJSON(w, 200, result)
		return nil
	}
	b, ok := httpserver.ReadOpenBody(w, r, "DefaultModelPayload", bodyLimit)
	if !ok {
		return nil
	}
	provider := b.String("provider", true, 255)
	model := b.String("model", true, 255)
	if !b.Valid(w) {
		return nil
	}
	if !domain.ValidType(typ) {
		return unknownType(typ)
	}
	ws, err := a.Service.Workspace(r.Context(), sc)
	if err != nil {
		return err
	}
	id, err := domain.ParseID(*provider)
	if err == nil {
		_, err = domain.Find(ws.Providers, id)
	}
	if err != nil {
		return identity.Reject(400, "bad_request", fmt.Sprintf("Provider %s does not exist.", *provider))
	}
	err = a.Service.SetDefault(r.Context(), ws, domain.Target{Provider: id, Model: *model, Type: typ})
	if errors.Is(err, domain.ErrMissing) || errors.Is(err, domain.ErrInvalid) {
		return identity.Reject(400, "bad_request", fmt.Sprintf("Model %s does not exist.", *model))
	}
	if err != nil {
		return err
	}
	result["provider"], result["model"] = *provider, *model
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func unknownType(typ string) error {
	return identity.Reject(422, "invalid_param", fmt.Sprintf("unknown model type '%s'", typ))
}
