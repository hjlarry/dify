package transport

import (
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a Share) oauthCookie(r *http.Request, nonce string) *http.Cookie {
	secure := httpserver.ParseTrustedProxies(a.Service.Auth.Config.TrustedProxyCIDRs).HTTPS(r)
	age := int(provider.OAuthTTL.Seconds())
	if nonce == "" {
		age = -1
	}
	return &http.Cookie{Name: "context_id", Value: nonce, Path: "/", MaxAge: age, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secure}
}

func (a Share) personalOAuth(r *http.Request, g connection.Guest, body map[string]any) (any, error) {
	req := usecase.GuestOAuthRequest{Connection: r.PathValue("connection_id")}
	revision, _ := body["connection_revision"].(string)
	if req.Connection != "" {
		id, err := uuid.Parse(revision)
		if err != nil || len(body) != 1 {
			return nil, identity.Reject(400, "invalid_param", "Invalid connection reauthorization payload.")
		}
		req.Ref.Revision = id.String()
	} else {
		invalid := identity.Reject(400, "invalid_param", "Invalid connection payload.")
		node, _ := body["node_id"].(string)
		ref, ok := connectionRef(node, revision)
		if !ok {
			return nil, invalid
		}
		req.Ref = ref
		raw, provided := body["name"]
		if provided && raw != nil {
			name, ok := raw.(string)
			if !ok || utf8.RuneCountInString(name) > 100 {
				return nil, invalid
			}
			req.Name = name
		}
		if len(body) != 2 && !provided || len(body) != 3 && provided {
			return nil, invalid
		}
	}
	scheme := "http"
	if httpserver.ParseTrustedProxies(a.Service.Auth.Config.TrustedProxyCIDRs).HTTPS(r) {
		scheme = "https"
	}
	origin := url.URL{Scheme: scheme, Host: r.Host, Path: "/api/connections/oauth"}
	req.CallbackBase = origin.String()
	return a.Service.BeginGuestOAuth(r.Context(), g, req)
}

func (a Share) personalCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	cookie, err := r.Cookie("context_id")
	if err != nil {
		a.connectionError(w, r, connection.ErrOAuth)
		return
	}
	name := r.PathValue("author") + "/" + r.PathValue("plugin") + "/" + r.PathValue("provider")
	saved, err := a.Service.CompleteGuestOAuth(r.Context(), name, cookie.Value, r.URL.RawQuery)
	if err != nil {
		a.connectionError(w, r, err)
		return
	}
	http.SetCookie(w, a.oauthCookie(r, ""))
	target := strings.TrimRight(a.Service.Auth.Config.AppWebURL, "/") + "/oauth-callback?connection_id=" + url.QueryEscape(saved.ID)
	http.Redirect(w, r, target, http.StatusFound)
}
