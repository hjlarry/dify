package transport

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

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

func (c Console) registerInner(mux *http.ServeMux) {
	// The account and mail endpoints authenticate before checking bootstrap.
	reset := c.innerKey(c.innerSetup(c.innerResetPassword))
	mux.HandleFunc("POST /inner/api/enterprise/accounts/{action}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := strings.CutSuffix(r.PathValue("action"), ":resetPassword")
		if !ok || len(id) != 36 || uuid.Validate(id) != nil {
			http.NotFound(w, r)
			return
		}
		r.SetPathValue("account", id)
		reset(w, r)
	})
}

func (c Console) innerResetPassword(w http.ResponseWriter, r *http.Request) {
	var input map[string]any
	if !httpserver.DecodeJSON(w, r, &input, bodyLimit) {
		return
	}
	raw, ok := input["new_password"]
	if !ok {
		httpserver.MissingFields(w, "new_password")
		return
	}
	password, ok := raw.(string)
	if !ok {
		httpserver.WriteError(w, 422, "unprocessable_entity", `[{"type": "string_type", "loc": ["new_password"], "msg": "Input should be a valid string"}]`)
		return
	}
	err := c.Auth.ResetInnerPassword(r.Context(), r.PathValue("account"), password)
	status, message := 200, "success"
	switch {
	case errors.Is(err, domain.ErrAccountMissing):
		status, message = 404, "account not found"
	case errors.Is(err, domain.ErrInvalidPassword):
		status, message = 400, err.Error()
	case err != nil:
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, status, map[string]string{"message": message})
}
