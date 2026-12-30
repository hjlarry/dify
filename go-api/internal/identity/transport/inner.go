package transport

import (
	"crypto/subtle"
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

// Inner guards administrative calls. Plugin and agent keys belong to
// different callers and must never grant access here.
func (c Console) Inner(next http.HandlerFunc) http.HandlerFunc {
	return c.innerSetup(c.innerKey(next))
}

func (c Console) innerKey(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !c.Auth.Config.InnerAPI {
			httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
			return
		}
		key := c.Auth.Config.InnerAPIKey
		provided := r.Header.Values("X-Inner-Api-Key")
		if key == "" || len(provided) != 1 || subtle.ConstantTimeCompare([]byte(provided[0]), []byte(key)) != 1 {
			httpserver.WriteError(w, 401, "inner_api_unauthorized", "Unauthorized.")
			return
		}
		next(w, r)
	}
}

func (c Console) innerSetup(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := c.Auth.RequireInstalled(r.Context()); err != nil {
			if errors.Is(err, domain.ErrNotSetup) && c.Auth.Config.InitPassword != "" {
				err = domain.ErrInitRequired
			}
			WriteError(w, err)
			return
		}
		next(w, r)
	}
}
