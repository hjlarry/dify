package transport

import (
	"net/http"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c Console) workspaceConfig(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	if r.Method == http.MethodGet {
		brand, err := c.Auth.WorkspaceBrand(sc)
		respond(w, brand, err)
		return
	}
	if err := c.Auth.RequireWorkspaceCustom(r.Context(), sc.ID); err != nil {
		WriteError(w, err)
		return
	}
	var in struct {
		Remove *bool   `json:"remove_webapp_brand"`
		Logo   *string `json:"replace_webapp_logo"`
	}
	if !decodeConsoleForm(w, r, &in) {
		return
	}
	c.editWorkspace(w, r, sc, domain.WorkspaceChanges{Remove: in.Remove, Logo: in.Logo})
}

func (c Console) workspaceInfo(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	var in struct {
		Name *string `json:"name"`
	}
	if !decodeConsoleForm(w, r, &in) {
		return
	}
	if in.Name == nil || utf8.RuneCountInString(*in.Name) > 255 {
		invalid(w, "Invalid workspace name.")
		return
	}
	c.editWorkspace(w, r, sc, domain.WorkspaceChanges{Name: in.Name})
}

func (c Console) editWorkspace(w http.ResponseWriter, r *http.Request, sc domain.ConsoleSubject, in domain.WorkspaceChanges) {
	next, err := c.Auth.Accounts.UpdateWorkspace(r.Context(), sc, in)
	if err != nil {
		WriteError(w, err)
		return
	}
	data, err := c.Auth.Summary(r.Context(), next, true)
	respond(w, map[string]any{"result": "success", "tenant": data}, err)
}

func (c Console) workspacePermission(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	data, err := c.Auth.WorkspacePermission(r.Context(), sc.ID)
	respond(w, data, err)
}
