package transport

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) registerEndpoints(mux *http.ServeMux) {
	const scene = "plugin_model_config"
	a.handle(mux, "GET", "endpoints/list", scene, a.endpointList)
	a.handle(mux, "GET", "endpoints/list/plugin", scene, a.endpointList)
	for path, op := range map[string]string{
		"POST endpoints": "setup", "POST endpoints/create": "setup",
		"PATCH endpoints/{id}": "update", "POST endpoints/update": "update",
		"DELETE endpoints/{id}": "remove", "POST endpoints/delete": "remove",
		"POST endpoints/enable": "enable", "POST endpoints/disable": "disable",
	} {
		method, route, _ := strings.Cut(path, " ")
		a.handle(mux, method, route, scene, a.endpointChange(op))
	}
}

func (a API) endpointList(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("page_size"))
	if page < 1 || size < 1 {
		return domain.ErrInvalid
	}
	plugin := ""
	if strings.HasSuffix(r.URL.Path, "/plugin") {
		plugin = q.Get("plugin_id")
		if plugin == "" {
			return domain.ErrInvalid
		}
	}
	rows, err := a.Service.Daemon.Endpoints(r.Context(), sc.Tenant, plugin, page, size)
	if err != nil {
		return err
	}
	template := a.Service.Auth.Config.EndpointURLTemplate
	for i := range rows {
		if err := rows[i].Prepare(template); err != nil {
			return err
		}
	}
	return pluginReply(w, "endpoints", rows, nil)
}

func (a API) endpointChange(op string) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		var in struct {
			ID         string `json:"endpoint_id"`
			Identifier string `json:"plugin_unique_identifier"`
			Name       string `json:"name"`
			Settings   object `json:"settings"`
		}
		if r.Method != "DELETE" && !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
			return nil
		}
		if id := r.PathValue("id"); id != "" {
			in.ID = id
		}
		edit := domain.EndpointChange{Action: op, ID: in.ID, Identifier: in.Identifier, Name: in.Name, Settings: in.Settings}
		err := a.Service.Daemon.ChangeEndpoint(r.Context(), sc, edit)
		return pluginReply(w, "success", true, err)
	}
}
