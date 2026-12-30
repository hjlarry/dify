package transport

import (
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const oauthEndpoints = "/openapi/v1/oauth"
const resourceMetadata = "/.well-known/oauth-protected-resource"
const serverMetadata = "/.well-known/oauth-authorization-server"

type mcpURLs struct {
	issuer, console string
	configured      bool
}

func (c Console) mcpURLs(r *http.Request) mcpURLs {
	cfg := c.Auth.Config
	scheme := "http"
	if httpserver.ParseTrustedProxies(cfg.TrustedProxyCIDRs).HTTPS(r) {
		scheme = "https"
	}
	requestBase := scheme + "://" + r.Host
	api, web := cfg.ServiceAPIURL, cfg.ConsoleWebURL
	configured := api != "" && web != ""
	if api == "" {
		api = requestBase
	}
	if web == "" {
		web = requestBase
	}
	return mcpURLs{issuer: strings.TrimRight(api, "/"), console: strings.TrimRight(web, "/"), configured: configured}
}

func (c Console) discoverMCP(w http.ResponseWriter, r *http.Request) {
	urls := c.mcpURLs(r)
	var body map[string]any
	if r.URL.Path == serverMetadata {
		var scopes []string
		for _, resource := range c.Auth.MCPResources() {
			if resource.Enabled {
				scopes = append(scopes, resource.Scopes...)
			}
		}
		if len(scopes) > 0 {
			base := urls.issuer + oauthEndpoints
			body = map[string]any{
				"issuer": urls.issuer, "authorization_endpoint": urls.console + "/account/mcp/authorize",
				"token_endpoint": base + "/token", "revocation_endpoint": base + "/revoke",
				"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
				"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
				"revocation_endpoint_auth_methods_supported": []string{"none"}, "scopes_supported": scopes,
				"client_id_metadata_document_supported": true, "authorization_response_iss_parameter_supported": true,
			}
			if !c.Auth.Config.DisableOAuthRegistration {
				body["registration_endpoint"] = base + "/register"
			}
		}
	} else {
		path := "/" + r.PathValue("resource_path")
		if r.URL.Path == resourceMetadata {
			path = domain.OriginalKnowledgeResource
		}
		for _, resource := range c.Auth.MCPResources() {
			if resource.Enabled && resource.Matches(path) {
				body = map[string]any{"resource": urls.issuer + path, "authorization_servers": []string{urls.issuer},
					"bearer_methods_supported": []string{"header"}, "resource_name": resource.Name, "scopes_supported": resource.Scopes}
				break
			}
		}
	}
	if body == nil {
		httpserver.WriteJSON(w, 404, map[string]string{"error": "not_found"})
		return
	}
	// A document derived from a request host is specific to this caller.
	w.Header().Set("Cache-Control", "no-store")
	if urls.configured {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	httpserver.WriteJSON(w, 200, body)
}
