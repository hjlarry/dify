package transport

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type connectionHandler func(*http.Request, connection.Guest) (any, error)

func (a Share) registerConnections(mux *http.ServeMux) {
	a.connection(mux, "GET /api/connections/credential-schema", 200, a.personalSchema)
	a.connection(mux, "GET /api/connections", 200, a.personalList)
	a.connection(mux, "GET /api/connections/{connection_id}", 200, a.personalGet)
	a.connection(mux, "GET /api/connections/{connection_id}/revision", 200, a.personalRevision)
}

func (a Share) connection(mux *http.ServeMux, route string, status int, handler connectionHandler) {
	secured := a.Auth.WebRequired(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		sub, _ := identity.Web(r.Context())
		guest, err := a.Service.PersonalGuest(sub)
		if err != nil {
			a.connectionError(w, r, err)
			return
		}
		out, err := handler(r, guest)
		if err != nil {
			a.connectionError(w, r, err)
			return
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

func (a Share) personalList(r *http.Request, g connection.Guest) (any, error) {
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

func (a Share) personalGet(r *http.Request, g connection.Guest) (any, error) {
	row, err := a.Service.Apps.PersonalConnection(r.Context(), g, r.PathValue("connection_id"))
	return row.Info, err
}

func (a Share) personalRevision(r *http.Request, g connection.Guest) (any, error) {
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

func (a Share) personalSchema(r *http.Request, g connection.Guest) (any, error) {
	q := r.URL.Query()
	ref, ok := connectionRef(q.Get("node_id"), q.Get("connection_revision"))
	if !ok || len(q) != 2 {
		return nil, identity.Reject(400, "invalid_param", "Invalid connection schema query.")
	}
	return a.Service.PersonalKeySchema(r.Context(), g, ref)
}
