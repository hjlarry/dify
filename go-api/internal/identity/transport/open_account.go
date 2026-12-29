package transport

import (
	"errors"
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

type openMembership struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Status    string `json:"status,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

func (o *OpenAPI) openAccount(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	account, spaces, current, err := o.Auth.OpenAccount(r.Context(), caller)
	if err != nil {
		WriteError(w, err)
		return
	}
	memberships := make([]openMembership, len(spaces))
	for i, s := range spaces {
		memberships[i] = openMembership{ID: s.ID, Name: s.Name, Role: s.Role}
	}
	httpserver.WriteJSON(w, 200, map[string]any{
		"subject_type": "account", "subject_email": account.Email, "subject_issuer": nil,
		"account":    map[string]string{"id": account.ID, "email": account.Email, "name": account.Name},
		"workspaces": memberships, "default_workspace_id": current,
	})
}

func (o *OpenAPI) openWorkspaces(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	page, ok := httpserver.ParseOpenPage(w, r, 20, true)
	if !ok {
		return
	}
	spaces, err := o.Auth.OpenWorkspaces(r.Context(), caller)
	if err != nil {
		WriteError(w, err)
		return
	}
	start, end := page.Bounds(len(spaces))
	rows := make([]openMembership, end-start)
	for i, s := range spaces[start:end] {
		rows[i] = openMembership{ID: s.ID, Name: s.Name, Role: s.Role, Status: s.Status}
	}
	page.Write(w, "get.workspace", nil, len(spaces), rows)
}

func (o *OpenAPI) openWorkspace(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	s := caller.Workspace
	httpserver.WriteJSON(w, 200, openMembership{ID: s.ID, Name: s.Name, Role: s.Role, Status: s.Status, CreatedAt: time.Unix(s.CreatedAt, 0).UTC().Format("2006-01-02T15:04:05")})
}

func (o *OpenAPI) switchWorkspace(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	s, err := o.Auth.Accounts.Switch(r.Context(), caller.Account, caller.Workspace.ID)
	if err != nil {
		if errors.Is(err, domain.ErrNotLinked) {
			err = domain.ErrOpenWorkspace
		}
		WriteError(w, err)
		return
	}
	caller.Workspace = &s
	o.openWorkspace(w, r, caller)
}
