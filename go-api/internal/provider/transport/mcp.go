package transport

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func (a API) registerMCP(mux *http.ServeMux) {
	const path = "tool-provider/mcp"
	a.handle(mux, "POST", path, "", a.mcp("create", false))
	a.handle(mux, "POST", path+"/auth", "", a.mcpAuth)
	mux.HandleFunc("GET /console/api/mcp/oauth/callback", a.mcpCallback)
	a.handle(mux, "PUT", path, "", a.mcp("set", false))
	a.handle(mux, "DELETE", path, "", a.mcp("delete", false))
	a.handle(mux, "GET", path+"/tools/{provider_id...}", "", a.mcp("describe", false))
	a.handle(mux, "GET", path+"/update/{provider_id...}", "", a.mcp("refresh", false))
}

func mcpObject(b *httpserver.OpenBody, key string) object {
	raw, _ := b.Take(key, false)
	if raw == nil {
		return nil
	}
	v, ok := raw.(object)
	if !ok {
		b.Reject(key, "dict_type", "Input should be a valid dictionary")
	}
	return v
}
func mcpTimeout(b *httpserver.OpenBody, config object, key string, fallback float64) float64 {
	raw, present := config[key]
	if !present {
		return fallback
	}
	var text string
	switch value := raw.(type) {
	case string:
		text = strings.TrimSpace(value)
	case json.Number:
		text = value.String()
	}
	n, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
		b.RejectAt([]any{"configuration", key}, "float_type", "Input should be a valid number")
		return fallback
	}
	return n
}

func mcpSettings(b *httpserver.OpenBody, open bool) usecase.MCPSettings {
	settings := usecase.MCPSettings{
		Address: toolString(b, "server_url"), Name: toolString(b, "name"), Icon: toolString(b, "icon"),
		IconType: toolString(b, "icon_type"), Background: b.StringDefault("icon_background", "", 0), Server: toolString(b, "server_identifier"),
		Headers: map[string]string{},
	}
	config := mcpObject(b, "configuration")
	settings.Timeout = mcpTimeout(b, config, "timeout", 30)
	settings.ReadTimeout = mcpTimeout(b, config, "sse_read_timeout", 300)
	for k, raw := range mcpObject(b, "headers") {
		v, ok := raw.(string)
		if !ok {
			b.RejectAt([]any{"headers", k}, "string_type", "Input should be a valid string")
		}
		settings.Headers[k] = v
	}
	if auth := mcpObject(b, "authentication"); len(auth) > 0 {
		id, ok := auth["client_id"].(string)
		if !ok {
			b.RejectAt([]any{"authentication", "client_id"}, "string_type", "Input should be a valid string")
		}
		settings.Auth = &usecase.MCPAuthentication{ClientID: id}
		if auth["client_secret"] != nil {
			secret, ok := auth["client_secret"].(string)
			if !ok {
				b.RejectAt([]any{"authentication", "client_secret"}, "string_type", "Input should be a valid string")
			}
			settings.Auth.Secret = &secret
		}
	}
	if !open {
		if mode := b.String("identity_mode", false, 0); mode != nil {
			if *mode != "off" && *mode != "idp_token" {
				b.Reject("identity_mode", "enum", "Input should be 'off' or 'idp_token'")
			}
			settings.Identity = *mode
		}
	}
	return settings
}

func openMCPDetail(v object) object {
	out := object{"tools": operationNames(domain.ToolObjects(v["tools"]), "name")}
	for _, key := range []string{"id", "name", "icon", "server_url", "server_identifier", "masked_headers", "authentication", "is_team_authorization", "is_dynamic_registration", "configuration", "identity_mode", "updated_at"} {
		out[key] = v[key]
	}
	return out
}

func (a API) mcp(op string, open bool) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		ctx := r.Context()
		if !open || op != "describe" {
			if err := a.Service.AllowMCP(ctx, sc); err != nil {
				return err
			}
		}
		id := r.PathValue("provider_id")
		status := http.StatusOK
		var settings usecase.MCPSettings
		if op == "create" || op == "set" || op == "delete" && !open {
			b, ok := httpserver.ReadOpenBody(w, r, "McpProviderPayload", bodyLimit)
			if !ok {
				return nil
			}
			if !open && op != "create" {
				id = toolString(b, "provider_id")
			}
			if op != "delete" {
				settings = mcpSettings(b, open)
				if !open && a.Service.Auth.Config.Edition != "ENTERPRISE" {
					settings.Identity = "off"
				}
			}
			if open && !b.Valid(w) || !open && !b.ValidFields(w) {
				return nil
			}
		}
		if op != "create" && id == "" {
			return publicationError(w, open, domain.ErrMissing)
		}
		var err error
		switch op {
		case "create", "set":
			id, err = a.Service.SaveMCP(ctx, sc, id, settings)
			if open && op == "create" {
				status = http.StatusCreated
			}
		case "delete":
			err = a.Service.Store.RemoveMCPConfiguration(ctx, sc, id)
		case "refresh":
			err = a.Service.RefreshMCP(ctx, sc, id)
		}
		if err != nil {
			return publicationError(w, open, err)
		}
		if op == "delete" || op == "set" && !open {
			httpserver.WriteJSON(w, 200, object{"result": "success"})
			return nil
		}
		v, err := a.Service.MCPDetails(ctx, sc, id)
		if err != nil {
			return publicationError(w, open, err)
		}
		if open {
			v = openMCPDetail(v)
		}
		httpserver.WriteJSON(w, status, v)
		return nil
	}
}

func (a API) mcpAuth(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	body, ok := httpserver.ReadOpenBody(w, r, "MCPAuthPayload", bodyLimit)
	if !ok {
		return nil
	}
	id := toolString(body, "provider_id")
	code := body.String("authorization_code", false, 0)
	if !body.ValidFields(w) {
		return nil
	}
	out, err := a.Service.AuthorizeMCP(r.Context(), sc, id, code != nil)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, out)
	return nil
}

func (a API) mcpCallback(w http.ResponseWriter, r *http.Request) {
	b := httpserver.OpenQuery(r)
	nonce, code := toolString(b, "state"), toolString(b, "code")
	if !b.ValidFields(w) {
		return
	}
	if err := a.Service.FinishMCP(r.Context(), nonce, code); err != nil {
		failure(w, err)
		return
	}
	http.Redirect(w, r, strings.TrimRight(a.Service.Auth.Config.ConsoleWebURL, "/")+"/oauth-callback", http.StatusFound)
}
