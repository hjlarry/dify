package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) workspaceEngine(w http.ResponseWriter, r *http.Request) {
	s, _ := domain.Console(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Engine      string `json:"engine"`
		WorkspaceID string `json:"workspace_id"`
	}
	if r.Method == http.MethodPut {
		if !httpserver.DecodeJSON(w, r, &in, 4096) {
			return
		}
		if in.WorkspaceID == "" || in.Engine == "" {
			invalid(w, "Both workspace_id and engine are required.")
			return
		}
	} else {
		in.WorkspaceID = s.ID
	}
	data, err := c.Auth.WorkspaceEngine(r.Context(), s, in.WorkspaceID, in.Engine)
	respond(w, data, err)
}
