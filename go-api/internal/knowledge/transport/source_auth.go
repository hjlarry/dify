package transport

import (
	"net/http"
	"net/url"
	"strings"

	auth "github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (a API) authorizeSource(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	query := r.URL.Query()
	if query.Has("credential_id") && query.Get("credential_id") == "" {
		return domain.ErrSourceCredential
	}
	link, nonce, err := a.Service.AuthorizeSource(r.Context(), s, providerPath(r), query.Get("credential_id"), query.Get("visibility"))
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: "context_id", Value: nonce, Path: "/", MaxAge: int(domain.SourceAuthorizationTTL.Seconds()), HttpOnly: true, Secure: a.Service.Auth.Config.SecureCookies(), SameSite: http.SameSiteLaxMode})
	return respond(w, 200, object{"authorization_url": link}, nil)
}

func (a API) exchangeSource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	q := r.URL.Query()
	nonce := q.Get("context_id")
	if cookie, err := r.Cookie("context_id"); err == nil && cookie.Value != "" {
		nonce = cookie.Value
	}
	raw := r.URL.RawQuery
	if q.Has("context_id") {
		keep := []string{}
		for _, pair := range strings.Split(raw, "&") {
			name, _, _ := strings.Cut(pair, "=")
			if key, err := url.QueryUnescape(name); err == nil && key != "context_id" && pair != "" {
				keep = append(keep, pair)
			}
		}
		raw = strings.Join(keep, "&")
	}
	if err := a.Service.ExchangeSource(r.Context(), providerPath(r), nonce, raw); err != nil {
		auth.WriteError(w, err)
		return
	}
	http.Redirect(w, r, strings.TrimRight(a.Service.Auth.Config.ConsoleWebURL, "/")+"/oauth-callback", http.StatusFound)
}
