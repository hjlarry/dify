package transport

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const consoleProvider = prefix + "oauth/provider"

func (c Console) registerProvider(mux *http.ServeMux) {
	mux.HandleFunc("POST "+consoleProvider, c.providerRequest(c.describeProvider))
	mux.HandleFunc("POST "+consoleProvider+"/token", c.providerRequest(c.exchangeProviderToken))
	mux.HandleFunc("POST "+consoleProvider+"/account", c.providerRequest(c.providerAccount))
	mux.HandleFunc("POST "+consoleProvider+"/authorize", c.Required(c.providerRequest(c.authorizeProvider)))
}

// Only the consent step uses a Studio account session. The other requests
// require installation but authenticate through the provider protocol.
func (c Console) providerRequest(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != consoleProvider+"/authorize" {
			if err := c.Auth.RequireInstalled(r.Context()); err != nil {
				WriteError(w, err)
				return
			}
		}
		content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if content != "application/json" && (!strings.HasPrefix(content, "application/") || !strings.HasSuffix(content, "+json")) {
			httpserver.WriteError(w, 415, "unsupported_media_type", "Did not attempt to load JSON data because the request Content-Type was not 'application/json'.")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

type providerClient struct {
	Client *string `json:"client_id"`
}

func readProviderPayload(w http.ResponseWriter, r *http.Request, payload any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err != nil || !json.Valid(raw) {
		httpserver.WriteError(w, 400, "bad_request", "Invalid JSON payload received or JSON payload is empty.")
		return false
	}
	if strings.TrimSpace(string(raw)) == "null" {
		httpserver.WriteError(w, 400, "bad_request", "client_id is required")
		return false
	}
	if json.Unmarshal(raw, payload) != nil {
		invalid(w, "Invalid request parameters.")
		return false
	}
	return true
}

func (c Console) describeProvider(w http.ResponseWriter, r *http.Request) {
	var in struct {
		providerClient
		Redirect *string `json:"redirect_uri"`
	}
	if !readProviderPayload(w, r, &in) {
		return
	}
	if in.Client == nil || in.Redirect == nil {
		invalid(w, "Invalid request parameters.")
		return
	}
	app, err := c.Auth.DescribeProvider(r.Context(), *in.Client, *in.Redirect)
	respond(w, app, err)
}

func (c Console) authorizeProvider(w http.ResponseWriter, r *http.Request) {
	var in providerClient
	if !readProviderPayload(w, r, &in) {
		return
	}
	if in.Client == nil {
		invalid(w, "Invalid request parameters.")
		return
	}
	sc, _ := domain.Console(r.Context())
	code, err := c.Auth.AuthorizeProvider(r.Context(), *in.Client, sc.AccountID)
	respond(w, map[string]string{"code": code}, err)
}

func (c Console) exchangeProviderToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		providerClient
		Type     *string `json:"grant_type"`
		Code     *string `json:"code"`
		Secret   *string `json:"client_secret"`
		Redirect *string `json:"redirect_uri"`
		Refresh  *string `json:"refresh_token"`
	}
	if !readProviderPayload(w, r, &in) {
		return
	}
	if in.Client == nil || in.Type == nil {
		invalid(w, "Invalid request parameters.")
		return
	}
	pair, err := c.Auth.ExchangeProviderGrant(r.Context(), *in.Client, usecase.ProviderGrant{
		Type: *in.Type, Code: in.Code, Secret: in.Secret, Redirect: in.Redirect, Refresh: in.Refresh,
	})
	respond(w, pair, err)
}

func (c Console) providerAccount(w http.ResponseWriter, r *http.Request) {
	var in providerClient
	if !readProviderPayload(w, r, &in) {
		return
	}
	if in.Client == nil {
		invalid(w, "Invalid request parameters.")
		return
	}
	access, reason := providerBearer(r.Header.Get("Authorization"))
	account, err := c.Auth.ProviderAccount(r.Context(), *in.Client, access)
	var rejection *domain.Rejection
	if errors.As(err, &rejection) && rejection.Status == 401 {
		if reason == "" {
			reason = rejection.Message
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		httpserver.WriteJSON(w, 401, map[string]string{"error": reason})
		return
	}
	respond(w, account, err)
}

func providerBearer(header string) (string, string) {
	if header == "" {
		return "", "Authorization header is required"
	}
	header = strings.TrimSpace(header)
	i := strings.IndexFunc(header, unicode.IsSpace)
	if i < 0 {
		return "", "Invalid Authorization header format"
	}
	if !strings.EqualFold(header[:i], "bearer") {
		return "", "token_type is invalid"
	}
	return strings.TrimSpace(header[i:]), ""
}
