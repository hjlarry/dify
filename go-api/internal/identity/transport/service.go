package transport

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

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

func (a ServiceAuth) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/end-users/{end_user_id}", a.Handler(false, nil, a.endUser))
}

func (a ServiceAuth) endUser(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("end_user_id"))
	if err != nil {
		WriteError(w, domain.ErrEndUserMissing)
		return
	}
	sub, _ := domain.Service(r.Context())
	v, err := a.Store.EndUser(r.Context(), sub, id.String())
	if err != nil {
		WriteError(w, err)
		return
	}
	// The release schema stores naive timestamps. Pydantic emits either
	// whole seconds or a full six-digit microsecond component.
	stamp := func(t time.Time) string {
		if t.Nanosecond() == 0 {
			return t.Format("2006-01-02T15:04:05")
		}
		return t.Format("2006-01-02T15:04:05.000000")
	}
	httpserver.WriteJSON(w, 200, map[string]any{
		"id": v.ID, "tenant_id": v.Tenant, "app_id": v.App, "type": v.Type,
		"external_user_id": v.ExternalID, "name": v.Name, "is_anonymous": v.Anonymous,
		"session_id": v.Session, "created_at": stamp(v.Created), "updated_at": stamp(v.Updated),
	})
}
