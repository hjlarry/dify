package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) mcp(mux *http.ServeMux) {
	mux.HandleFunc("POST /mcp/server/{server_code}/mcp", a.mcpRequest)
	const path = "/apps/{app}/server"
	a.handle(mux, "GET", path, a.layoutScene(), false, a.server)
	a.handle(mux, "POST", path, "app_edit", false, a.saveServer)
	a.handle(mux, "PUT", path, "app_edit", false, a.saveServer)
	a.handle(mux, "POST", path+"/refresh", "app_edit", false, a.refreshServer)
}

func (a API) server(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	item, err := a.Service.Apps.MCPServer(r.Context(), s)
	if err != nil {
		return err
	}
	if item == nil {
		httpserver.WriteJSON(w, 200, map[string]any{})
		return nil
	}
	httpserver.WriteJSON(w, 200, item)
	return nil
}

func (a API) saveServer(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	if !canEdit(r) {
		return domain.ErrForbidden
	}
	var in domain.ServerUpdate
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	status := 200
	if r.Method == "POST" {
		status = 201
		in.ID, in.Status = "", ""
	} else if in.ID == "" {
		return domain.ErrInvalid
	}
	item, err := a.Service.Apps.SaveMCP(r.Context(), s, in)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, status, item)
	return nil
}

func (a API) refreshServer(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	if !canEdit(r) {
		return domain.ErrForbidden
	}
	item, err := a.Service.Apps.RefreshMCP(r.Context(), s)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, item)
	return nil
}
