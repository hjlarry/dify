package transport

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type connectionHandler func(*http.Request, connection.Guest, map[string]any) (any, error)

func (a Share) registerConnections(mux *http.ServeMux) {
	a.connection(mux, "POST /api/connections/oauth/authorization-url", 200, a.personalOAuth)
	a.connection(mux, "POST /api/connections/{connection_id}/reauthorize", 200, a.personalOAuth)
	mux.HandleFunc("GET /api/connections/oauth/{author}/{plugin}/{provider}/callback", a.personalCallback)
	a.guestRoute(mux, "POST /api/connections/preflight", 200, false, a.preflight)
	a.guestRoute(mux, "GET /api/connections/configuration", 200, false, a.getConfiguration)
	a.guestRoute(mux, "PUT /api/connections/configuration", 200, false, a.saveConfiguration)
	a.connection(mux, "GET /api/connections/credential-schema", 200, a.personalSchema)
	a.connection(mux, "GET /api/connections", 200, a.personalList)
	a.connection(mux, "POST /api/connections", 201, a.personalWrite)
	a.connection(mux, "PATCH /api/connections/{connection_id}", 200, a.personalWrite)
	a.connection(mux, "DELETE /api/connections/{connection_id}", 204, func(r *http.Request, g connection.Guest, _ map[string]any) (any, error) {
		return nil, a.Service.DeletePersonalConnection(r.Context(), g, r.PathValue("connection_id"))
	})
	a.connection(mux, "GET /api/connections/{connection_id}", 200, a.personalGet)
	a.connection(mux, "GET /api/connections/{connection_id}/revision", 200, a.personalRevision)
}

func (a Share) connection(mux *http.ServeMux, route string, status int, handler connectionHandler) {
	a.guestRoute(mux, route, status, true, handler)
}
func (a Share) guestRoute(mux *http.ServeMux, route string, status int, personal bool, handler connectionHandler) {
	secured := a.Auth.WebRequired(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		sub, _ := identity.Web(r.Context())
		guest, err := a.Service.PersonalGuest(sub, personal)
		if err != nil {
			a.connectionError(w, r, err)
			return
		}
		var body map[string]any
		if r.Method == "POST" || r.Method == "PUT" || r.Method == "PATCH" {
			if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
				return
			}
		}
		out, err := handler(r, guest, body)
		if err != nil {
			a.connectionError(w, r, err)
			return
		}
		if start, ok := out.(usecase.GuestAuthorization); ok {
			http.SetCookie(w, a.oauthCookie(r, start.ContextID))
		}
		if status == http.StatusNoContent {
			w.WriteHeader(status)
			return
		}
		httpserver.WriteJSON(w, status, out)
	})
	// Mirror the UUID path converter before authentication, so static resource
	// names never resolve as connection IDs.
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		if raw := r.PathValue("connection_id"); raw != "" {
			id, err := uuid.Parse(raw)
			if len(raw) != 36 || err != nil {
				http.NotFound(w, r)
				return
			}
			r.SetPathValue("connection_id", id.String())
		}
		secured(w, r)
	})
}

func (a Share) connectionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, connection.ErrRevisionChanged):
		var revision any
		var change *connection.RevisionChange
		if errors.As(err, &change) && change.Current != "" {
			revision = change.Current
		}
		httpserver.WriteJSON(w, 409, map[string]any{"status": 409, "code": "connection_revision_changed", "message": "The connection requirements changed. Refresh and confirm again.", "details": map[string]any{"connection_revision": revision}})
		return
	case errors.Is(err, connection.ErrCheckUnavailable):
		err = identity.Reject(503, "credential_check_unavailable", "Credential validation is temporarily unavailable.")
	case errors.Is(err, connection.ErrOAuth):
		err = identity.Reject(400, "connection_oauth_failed", "OAuth authorization could not be completed. Start authorization again.")
	case errors.Is(err, connection.ErrReconnect):
		err = identity.Reject(409, "connection_reauthorization_required", "The OAuth client changed or is unavailable. Start authorization again.")
	case errors.Is(err, connection.ErrCredentials):
		err = identity.Reject(400, "connection_credentials_invalid", "Invalid credentials for this provider.")
	case errors.Is(err, connection.ErrConflict):
		err = identity.Reject(409, "connection_conflict", "Connection changed during the operation.")
	case errors.Is(err, connection.ErrSecret):
		err = identity.Reject(503, "connection_credentials_unavailable", "Connection credentials are temporarily unavailable.")
	case errors.Is(err, connection.ErrConversation):
		err = identity.Reject(404, "not_found", "Conversation Not Exists.")
	case errors.Is(err, connection.ErrNotFound):
		err = identity.Reject(404, "connection_not_found", "Connection not found.")
	case errors.Is(err, connection.ErrLogin):
		err = identity.Reject(401, "end_user_login_required", "Sign in to use personal connections.")
	case errors.Is(err, connection.ErrIdentity):
		err = identity.Reject(401, "unauthorized", "Invalid connection identity.")
	case errors.Is(err, connection.ErrConfiguration):
		err = identity.Reject(400, "connection_configuration_invalid", "The connection is not compatible with this tool configuration.")
	}
	a.Auth.WebError(w, r, err)
}

func (a Share) personalList(r *http.Request, g connection.Guest, _ map[string]any) (any, error) {
	q := r.URL.Query()
	filter := connection.Query{Provider: q.Get("provider"), Limit: 20}
	invalid := identity.Reject(400, "invalid_param", "Invalid connection query.")
	for k := range q {
		switch k {
		case "provider":
			if filter.Provider == "" || utf8.RuneCountInString(filter.Provider) > 255 {
				return nil, invalid
			}
		case "cursor":
			raw := q.Get(k)
			if raw == "" || len(raw) > 1024 {
				return nil, invalid
			}
			id, err := uuid.Parse(raw)
			if err != nil {
				return nil, identity.Reject(400, "invalid_param", "Invalid connection cursor.")
			}
			filter.Cursor = id.String()
		case "limit":
			limit, err := httpserver.OpenInteger(q.Get(k))
			if err != nil || limit < 1 || limit > 100 {
				return nil, invalid
			}
			filter.Limit = limit
		default:
			return nil, invalid
		}
	}
	return a.Service.Apps.PersonalConnections(r.Context(), g, filter)
}

func (a Share) personalGet(r *http.Request, g connection.Guest, _ map[string]any) (any, error) {
	row, err := a.Service.Apps.PersonalConnection(r.Context(), g, r.PathValue("connection_id"))
	return row.Info, err
}

func (a Share) personalRevision(r *http.Request, g connection.Guest, _ map[string]any) (any, error) {
	revision, err := a.Service.PersonalRevision(r.Context(), g, r.PathValue("connection_id"))
	return map[string]string{"connection_revision": revision}, err
}

func connectionRef(node, revision string) (connection.Reference, bool) {
	id, err := uuid.Parse(revision)
	if err != nil || node == "" || utf8.RuneCountInString(node) > 255 {
		return connection.Reference{}, false
	}
	return connection.Reference{Node: node, Revision: id.String()}, true
}

func (a Share) personalSchema(r *http.Request, g connection.Guest, _ map[string]any) (any, error) {
	q := r.URL.Query()
	ref, ok := connectionRef(q.Get("node_id"), q.Get("connection_revision"))
	if !ok || len(q) != 2 {
		return nil, identity.Reject(400, "invalid_param", "Invalid connection schema query.")
	}
	return a.Service.PersonalKeySchema(r.Context(), g, ref)
}

func (a Share) personalWrite(r *http.Request, g connection.Guest, body map[string]any) (any, error) {
	create := r.Method == http.MethodPost
	invalid := identity.Reject(400, "invalid_param", "Invalid connection payload.")
	var input usecase.KeyInput
	for k, v := range body {
		switch k {
		case "name":
			if v == nil && create {
				continue
			}
			name, ok := v.(string)
			if !ok || !create && name == "" || utf8.RuneCountInString(name) > 100 {
				return nil, invalid
			}
			input.Name = name
		case "credentials":
			data, _ := v.(map[string]any)
			if len(data) == 0 {
				return nil, invalid
			}
			input.Credentials = data
		case "connection_revision":
			raw, _ := v.(string)
			id, err := uuid.Parse(raw)
			if err != nil {
				return nil, invalid
			}
			input.Revision = id.String()
		case "node_id":
			if !create {
				return nil, invalid
			}
			input.Node, _ = v.(string)
		default:
			return nil, invalid
		}
	}
	if create {
		if input.Credentials == nil || input.Revision == "" || input.Node == "" || utf8.RuneCountInString(input.Node) > 255 {
			return nil, invalid
		}
		return a.Service.CreatePersonalKey(r.Context(), g, input)
	}
	if input.Credentials == nil && input.Name == "" || input.Credentials != nil && input.Revision == "" {
		return nil, invalid
	}
	return a.Service.EditPersonalConnection(r.Context(), g, r.PathValue("connection_id"), input)
}
