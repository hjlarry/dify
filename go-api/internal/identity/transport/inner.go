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
	mux.HandleFunc("POST /inner/api/enterprise/workspace", c.Inner(c.innerWorkspace(false)))
	mux.HandleFunc("POST /inner/api/enterprise/workspace/member", c.Inner(c.innerJoinMember))
	mux.HandleFunc("POST /inner/api/enterprise/workspace/ownerless", c.Inner(c.innerWorkspace(true)))
	// The account and mail endpoints authenticate before checking bootstrap.
	mail := c.innerKey(c.innerSetup(c.innerSendMail))
	mux.HandleFunc("POST /inner/api/enterprise/mail", mail)
	mux.HandleFunc("POST /inner/api/billing/mail", mail)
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
	b, ok := httpserver.ReadModel(w, r, "AccountPasswordResetPayload", bodyLimit)
	if !ok {
		return
	}
	password := b.String("new_password", true, 0)
	if !b.ValidModel(w) {
		return
	}
	err := c.Auth.ResetInnerPassword(r.Context(), r.PathValue("account"), *password)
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

func (c Console) innerSendMail(w http.ResponseWriter, r *http.Request) {
	b, ok := httpserver.ReadModel(w, r, "InnerMailPayload", bodyLimit)
	if !ok {
		return
	}
	raw, present := b.Take("to", true)
	to, valid := raw.([]any)
	if present && !valid {
		b.Reject("to", "list_type", "Input should be a valid list")
	} else if valid && len(to) == 0 {
		b.Reject("to", "too_short", "List should have at least 1 item after validation, not 0")
	}
	addresses := make([]string, len(to))
	for i, v := range to {
		if addresses[i], ok = v.(string); !ok {
			b.RejectAt([]any{"to", i}, "string_type", "Input should be a valid string")
		}
	}
	subject := b.String("subject", true, 0)
	body := b.String("body", true, 0)
	raw, _ = b.Take("substitutions", false)
	substitutions, ok := raw.(map[string]any)
	if raw != nil && !ok {
		b.Reject("substitutions", "dict_type", "Input should be a valid dictionary")
	}
	if !b.ValidModel(w) {
		return
	}
	message := domain.InnerMail{To: addresses, Subject: *subject, Body: *body, Substitutions: substitutions}
	if err := c.Auth.QueueInnerMail(r.Context(), message); err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]string{"message": "success"})
}
