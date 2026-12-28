package transport

import (
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) credentials(root *http.ServeMux) {
	const keyRoute = "/console/api/api-key-auth/data-source"
	a.handle(root, "GET", keyRoute, "", false, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		rows, err := a.Service.Store.SourceKeys(r.Context(), s.Tenant)
		return respond(w, 200, object{"sources": rows}, err)
	})
	a.handle(root, "POST", keyRoute+"/binding", "credential_create", true, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		var in domain.SourceKeyInput
		if !httpserver.DecodeJSON(w, r, &in, maxBody) {
			return nil
		}
		return success(w, a.Service.BindSourceKey(r.Context(), s, in))
	})
	a.handle(root, "DELETE", keyRoute+"/{binding}", "credential_manage", true, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		return respond(w, 204, nil, a.Service.Store.DeleteSourceKey(r.Context(), s.Tenant, r.PathValue("binding")))
	})
	const prefix = "/console/api/auth/plugin/datasource/"
	for _, list := range []string{"list", "default-list"} {
		a.handle(root, "GET", prefix+list, "", false, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
			values, err := a.Service.SourceList(r.Context(), s, list == "default-list")
			return respond(w, 200, object{"result": values}, err)
		})
	}
	for _, base := range []string{"{name}", "{org}/{plugin}/{name}"} {
		oauth := "/console/api/oauth/plugin/" + base + "/datasource/"
		a.handle(root, "GET", oauth+"get-authorization-url", "credential_manage", false, a.authorizeSource)
		root.HandleFunc("GET "+oauth+"callback", a.exchangeSource)
		a.handle(root, "GET", prefix+base, "credential_manage", false, a.sourceCredentials("list"))
		for _, op := range []string{"create", "default", "update", "update-name", "delete", "custom-client"} {
			path, scene := prefix+base, "credential_manage"
			if op == "create" {
				scene = "credential_create"
			} else {
				path += "/" + op
			}
			a.handle(root, "POST", path, scene, false, a.sourceCredentials(op))
		}
		a.handle(root, "DELETE", prefix+base+"/custom-client", "credential_manage", false, a.sourceCredentials("custom-client"))
	}
}
func providerPath(r *http.Request) string {
	if org := r.PathValue("org"); org != "" {
		return strings.Join([]string{org, r.PathValue("plugin"), r.PathValue("name")}, "/")
	}
	return r.PathValue("name")
}
func (a API) sourceCredentials(op string) action {
	return func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		id, err := provider.ParseID(providerPath(r))
		if err != nil {
			return domain.Invalid("Invalid plugin id")
		}
		if op == "list" {
			rows, err := a.Service.CredentialList(r.Context(), s, id)
			return respond(w, 200, object{"result": rows}, err)
		}
		var in usecase.CredentialInput
		if r.Method == "POST" && !httpserver.DecodeJSON(w, r, &in, maxBody) {
			return nil
		}
		if op == "custom-client" {
			return success(w, a.Service.SaveClient(r.Context(), s, id, in, r.Method == "DELETE"))
		}
		status := 200
		if op == "update" {
			status = 201
		}
		return respond(w, status, object{"result": "success"}, a.Service.SaveSource(r.Context(), s, id, op, in))
	}
}
