package transport

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) registerMCPOAuth(mux *http.ServeMux) {
	for _, base := range []string{oauthEndpoints, domain.OriginalKnowledgeResource + "/oauth"} {
		mux.HandleFunc("POST "+base+"/register", c.registerMCPClient)
		mux.HandleFunc("POST "+base+"/token", c.mcpToken)
		mux.HandleFunc("POST "+base+"/revoke", c.mcpRevoke)
	}
}

func writeMCPOAuthError(w http.ResponseWriter, err error) {
	var rejection *domain.Rejection
	var limit *usecase.MCPThrottle
	if errors.As(err, &limit) {
		w.Header().Set("Retry-After", strconv.Itoa(limit.RetryAfter))
		rejection = limit.Rejection
	} else if !errors.As(err, &rejection) {
		rejection = domain.Reject(503, "temporarily_unavailable", "MCP authorization is temporarily unavailable")
	}
	httpserver.WriteJSON(w, rejection.Status, map[string]any{"error": rejection.Code, "error_description": rejection.Message})
}

func readMCPBody(r *http.Request, limit int64) ([]byte, error) {
	if r.ContentLength <= limit {
		raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			return nil, domain.Reject(400, "invalid_request", "Could not read request body")
		}
		if int64(len(raw)) <= limit {
			return raw, nil
		}
	}
	return nil, domain.Reject(413, "payload_too_large", "The request body is too large")
}

func (c Console) registerMCPClient(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := c.Auth.RequireMCP(); err != nil {
		writeMCPOAuthError(w, err)
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var body map[string]any
	if media == "application/json" || strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json") {
		raw, err := readMCPBody(r, domain.ClientMetadataLimit)
		if err != nil {
			writeMCPOAuthError(w, err)
			return
		}
		if json.Unmarshal(raw, &body) != nil {
			body = nil
		}
	}
	if body == nil {
		writeMCPOAuthError(w, domain.Reject(400, "invalid_client_metadata", "Body must be a JSON object"))
		return
	}
	ip := httpserver.ParseTrustedProxies(c.Auth.Config.TrustedProxyCIDRs).ClientIP(r)
	if ip == "" {
		ip = remoteIP(r)
	}
	client, err := c.Auth.RegisterMCPClient(r.Context(), body, ip)
	if err != nil {
		writeMCPOAuthError(w, err)
		return
	}
	httpserver.WriteJSON(w, 201, map[string]any{"client_id": client.ClientID, "client_id_issued_at": client.IssuedAt.Unix(), "client_name": client.Name, "redirect_uris": client.Redirects, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
}

func parseMCPTokenForm(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	w.Header().Set("Cache-Control", "no-store")
	raw, err := readMCPBody(r, bodyLimit)
	if err != nil {
		if e, ok := err.(*domain.Rejection); ok && e.Status == 413 {
			err = domain.Reject(413, "invalid_request", e.Message)
		}
		writeMCPOAuthError(w, err)
		return nil, false
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	values := map[string]any{}
	if strings.HasSuffix(media, "json") {
		if len(raw) != 0 && (json.Unmarshal(raw, &values) != nil || values == nil) {
			writeMCPOAuthError(w, domain.Reject(400, "invalid_request", "Body must be a JSON object"))
			return nil, false
		}
	} else {
		parsed, err := url.ParseQuery(string(raw))
		if err != nil {
			writeMCPOAuthError(w, domain.Reject(400, "invalid_request", "Invalid form data"))
			return nil, false
		}
		for key, items := range parsed {
			values[key] = items[len(items)-1]
		}
	}
	return values, true
}

func (c Console) mcpToken(w http.ResponseWriter, r *http.Request) {
	form, ok := parseMCPTokenForm(w, r)
	if !ok {
		return
	}
	pair, err := c.Auth.ExchangeMCP(r.Context(), form, c.mcpURLs(r).issuer)
	if err != nil {
		writeMCPOAuthError(w, err)
		return
	}
	w.Header().Set("Pragma", "no-cache")
	httpserver.WriteJSON(w, 200, pair)
}

func (c Console) mcpRevoke(w http.ResponseWriter, r *http.Request) {
	form, ok := parseMCPTokenForm(w, r)
	if !ok {
		return
	}
	token, _ := form["token"].(string)
	if err := c.Auth.RevokeMCPToken(r.Context(), token); err != nil {
		writeMCPOAuthError(w, err)
		return
	}
	w.WriteHeader(200)
}
