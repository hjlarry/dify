package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

// WriteError maps identity failures without exposing database or remote errors.
func WriteError(w http.ResponseWriter, err error) {
	var rejection *domain.Rejection
	if !errors.As(err, &rejection) {
		httpserver.WriteError(w, 503, "service_unavailable", "Service temporarily unavailable.")
		return
	}
	if rejection.Status == 401 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="api"`)
		httpserver.WriteAccessError(w, rejection.Status, rejection.Code, rejection.Message)
		return
	}
	httpserver.WriteError(w, rejection.Status, rejection.Code, rejection.Message)
}

type ServiceAuth struct{ Store domain.ServiceStore }
type UserInput = func(r *http.Request) (string, error)

// Handler authenticates the key before consuming the body. A non-nil input
// validates the request before a second authorization and end-user creation.
// Without a user argument the request carries the workspace owner.
func (a ServiceAuth) Handler(required bool, input UserInput, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		key := domain.ServiceKey{Token: domain.Bearer(r.Header.Get("Authorization")), AppID: r.Header.Get("X-Dify-App-ID")}
		if key.Token == "" {
			WriteError(w, domain.ErrNoBearer)
			return
		}
		sub, err := a.Store.Resolve(r.Context(), key, input != nil)
		if err != nil {
			WriteError(w, err)
			return
		}
		r = r.WithContext(domain.WithService(r.Context(), sub))
		if input != nil {
			user, err := input(r)
			if err != nil {
				WriteError(w, err)
				return
			}
			session, err := domain.SessionID(user, required)
			if err != nil {
				WriteError(w, err)
				return
			}
			sub, err = a.Store.Provision(r.Context(), key, sub, session)
			if err != nil {
				WriteError(w, err)
				return
			}
			r = r.WithContext(domain.WithService(r.Context(), sub))
		}
		next(w, r)
	}
}

func QueryUser(r *http.Request) (string, error) { return r.URL.Query().Get("user"), nil }
