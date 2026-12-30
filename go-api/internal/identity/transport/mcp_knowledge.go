package transport

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c Console) RegisterKnowledgeMCP(mux *http.ServeMux, next func(http.ResponseWriter, *http.Request, domain.KnowledgeConnection, string, []byte)) {
	for _, path := range []string{domain.KnowledgeResource, domain.OriginalKnowledgeResource} {
		for _, method := range []string{"GET", "DELETE"} {
			mux.HandleFunc(method+" "+path, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Allow", "POST")
				writeMCPOAuthError(w, domain.Reject(405, "method_not_allowed", "Use POST"))
			})
		}
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if !c.knowledgeOrigin(r) {
				writeMCPOAuthError(w, domain.Reject(403, "forbidden_origin", "Origin not allowed"))
				return
			}
			if cfg := c.Auth.Config; !cfg.KnowledgeFS || cfg.DisableKnowledgeMCP {
				writeMCPOAuthError(w, domain.Reject(404, "not_found", "MCP connections are not enabled"))
				return
			}
			token := openToken(r)
			if token == "" {
				w.Header().Set("WWW-Authenticate", c.mcpChallenge(r, path, "knowledge:read", ""))
				writeMCPOAuthError(w, domain.Reject(401, "unauthorized", "Sign in to use the knowledge base"))
				return
			}
			conn, err := c.Auth.KnowledgeBearer(r.Context(), token)
			if err != nil {
				var limit domain.BearerLimit
				if errors.As(err, &limit) {
					openAuthError(w, err)
					return
				}
				if errors.Is(err, domain.ErrKnowledgeToken) {
					w.Header().Set("WWW-Authenticate", c.mcpChallenge(r, path, "knowledge:read", "invalid_token"))
				}
				writeMCPOAuthError(w, err)
				return
			}
			body, err := readMCPBody(r, 1<<20)
			if err != nil {
				writeMCPOAuthError(w, err)
				return
			}
			next(w, r, conn, c.mcpURLs(r).console, body)
		})
	}
}

func (c Console) knowledgeOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	origin := strings.TrimRight(origins[0], "/")
	if origins[0] == "" {
		return true
	}
	cfg := c.Auth.Config
	if cfg.ConsoleWebURL == "" && cfg.ServiceAPIURL == "" {
		parsed, err := url.Parse(origin)
		return err == nil && domain.MCPLoopbackURL(parsed)
	}
	for _, base := range []string{cfg.ConsoleWebURL, cfg.ServiceAPIURL} {
		if u, err := url.Parse(base); err == nil && u.Host != "" && origin == u.Scheme+"://"+u.Host {
			return true
		}
	}
	return false
}
