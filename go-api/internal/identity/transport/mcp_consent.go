package transport

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

// Approval can create a credential acting as the signed-in account.
// A header alone or an administrative API key cannot approve consent.
func (c Console) browserApproval(next http.HandlerFunc) http.HandlerFunc {
	required := c.Required(next)
	return func(w http.ResponseWriter, r *http.Request) {
		if c.cookie(r, "access_token") == "" || c.Auth.CheckAdminKey(domain.Bearer(r.Header.Get("Authorization"))) == nil {
			WriteError(w, domain.Reject(401, "unauthorized", "This action requires a browser session."))
			return
		}
		required(w, r)
	}
}

func (c Console) mcpConsent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var payload struct {
		usecase.MCPRequest
		usecase.MCPAnswer
	}
	if r.Method == http.MethodPost {
		if !httpserver.DecodeJSON(w, r, &payload, bodyLimit) {
			return
		}
		if payload.Approve == nil || payload.Workspace == nil || len(payload.Scopes) > 16 || payload.Reach != nil && *payload.Reach != "all" && *payload.Reach != "workspace" ||
			payload.Knowledge != nil && (payload.Knowledge.IDs == nil || len(payload.Knowledge.IDs) > 100) {
			invalid(w, "Invalid MCP authorization decision.")
			return
		}
	} else {
		q := r.URL.Query()
		payload.MCPRequest = usecase.MCPRequest{ResponseType: q.Get("response_type"), ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"), Challenge: q.Get("code_challenge"), Method: q.Get("code_challenge_method"), Resource: q.Get("resource"), State: q.Get("state"), Scope: q.Get("scope")}
	}
	size := utf8.RuneCountInString
	if size(payload.ClientID) > 2048 || size(payload.RedirectURI) > 2048 || size(payload.Challenge) > 128 || size(payload.Method) > 16 || size(payload.Scope) > 512 || size(payload.Resource) > 2048 || size(payload.State) > 1024 {
		invalid(w, "Invalid MCP authorization request.")
		return
	}
	sc, _ := domain.Console(r.Context())
	issuer := c.mcpURLs(r).issuer
	if r.Method == http.MethodPost {
		redirect, err := c.Auth.DecideMCP(r.Context(), sc, issuer, payload.MCPRequest, payload.MCPAnswer)
		if err != nil {
			writeConsentError(w, err)
			return
		}
		httpserver.WriteJSON(w, 200, map[string]string{"redirect_to": redirect})
		return
	}
	page, err := c.Auth.DescribeMCP(r.Context(), sc, issuer, payload.MCPRequest)
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{
		"resource": map[string]any{"name": page.Resource.Name, "path": page.Resource.Path, "scopes": page.Resource.Scopes},
		"form":     map[string]any{"reaches": page.Resource.Reaches()},
		"client":   map[string]string{"kind": page.Client.Kind, "name": page.Client.Name, "redirect_host": page.RedirectHost},
		"scopes":   page.Scopes, "workspace": map[string]string{"id": sc.ID, "name": sc.Name}, "knowledge_bases": page.Knowledge,
	})
}

func writeConsentError(w http.ResponseWriter, err error) {
	var detailed *domain.MCPConsentError
	if errors.As(err, &detailed) {
		httpserver.WriteJSON(w, detailed.Status, httpserver.ErrorResponse{Status: detailed.Status, Code: detailed.Code, Message: detailed.Message, Details: detailed.Details})
	} else {
		WriteError(w, err)
	}
}
