package transport

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const productSpace = spaceRoot + "/spaces/{control_space_id}"

type spaceAction func(http.ResponseWriter, *http.Request, identity.ConsoleSubject) error

func (a API) consoleSpace(fn spaceAction, metered bool) http.HandlerFunc {
	return a.Required(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		user, ok := identity.Console(r.Context())
		if !ok {
			writeError(w, identity.ErrSession)
			return
		}
		if metered {
			if err := a.Service.CheckKnowledgeRate(r.Context(), user.ID); err != nil {
				writeError(w, err)
				return
			}
		}
		if a.Service.Spaces == nil {
			httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
			return
		}
		if err := fn(w, r, user); err != nil {
			writeProductError(w, err)
		}
	})
}

func (a API) registerSpaceAdmin(mux *http.ServeMux) {
	mux.HandleFunc("GET "+spaceRoot+"/spaces", a.consoleSpace(a.listSpaces, false))
	mux.HandleFunc("POST "+spaceRoot+"/spaces", a.consoleSpace(a.createSpace, true))
	mux.HandleFunc("GET "+productSpace, a.consoleSpace(a.getSpace, false))
	mux.HandleFunc("PATCH "+productSpace, a.consoleSpace(a.updateSpace, true))
	mux.HandleFunc("DELETE "+productSpace, a.consoleSpace(a.deleteSpace, true))
	mux.HandleFunc("GET "+productSpace+"/app-bindings", a.consoleSpace(a.spaceBindings, false))
	mux.HandleFunc("PUT "+productSpace+"/app-bindings", a.consoleSpace(a.spaceBindings, true))
	mux.HandleFunc("DELETE "+productSpace+"/app-bindings/{caller_kind}/{app_id}", a.consoleSpace(a.spaceBindings, true))
	mux.HandleFunc("GET "+productSpace+"/permissions", a.consoleSpace(a.spaceMembers, false))
	mux.HandleFunc("PUT "+productSpace+"/members", a.consoleSpace(a.spaceMembers, true))
	mux.HandleFunc("GET "+productSpace+"/external-access", a.consoleSpace(a.externalAccess, false))
	mux.HandleFunc("PUT "+productSpace+"/external-access", a.consoleSpace(a.externalAccess, true))
	mux.HandleFunc("GET "+productSpace+"/tags", a.consoleSpace(a.spaceTags, false))
	mux.HandleFunc("PUT "+productSpace+"/tags", a.consoleSpace(a.spaceTags, true))
}

func isProductJSON(r *http.Request) bool {
	content, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	content = strings.ToLower(strings.TrimSpace(content))
	return content == "application/json" || strings.HasPrefix(content, "application/") && strings.HasSuffix(content, "+json")
}

func productBody(w http.ResponseWriter, r *http.Request) (object, error) {
	body, err := productObject(w, r)
	if err == nil && body == nil {
		body = object{}
	}
	return body, err
}
func productObject(w http.ResponseWriter, r *http.Request) (object, error) {
	if !isProductJSON(r) {
		return nil, domain.ErrProductRequest
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	decoder.UseNumber()
	var body object
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, domain.ErrProductRequest
	}
	return body, nil
}

func (a API) spaceMembers(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	var members []domain.SpaceMember
	if r.Method == "PUT" {
		body, err := productBody(w, r)
		values, ok := body["members"].([]any)
		if err != nil || !ok || len(body) != 1 || len(values) > 1000 {
			return domain.ErrProductRequest
		}
		members = make([]domain.SpaceMember, len(values))
		for i, value := range values {
			m, _ := value.(object)
			id, _ := m["account_id"].(string)
			role, _ := m["role"].(string)
			if len(m) != 2 || id == "" || !slices.Contains([]string{"owner", "editor", "viewer"}, role) {
				return domain.ErrProductRequest
			}
			members[i] = domain.SpaceMember{Account: id, Role: role}
		}
	}
	if err := a.Service.SpaceGate.Require(r.Context(), user.ID); err != nil {
		return err
	}
	subject, err := a.Service.SpaceSubject(r.Context(), user.ID, user.AccountID, r.PathValue("control_space_id"))
	if err != nil {
		return err
	}
	rows, err := a.Service.Store.SpaceMembers(r.Context(), subject, members)
	return respond(w, 200, object{"data": rows}, err)
}

func (a API) externalAccess(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	var change *domain.SpaceExternalChange
	if r.Method == "PUT" {
		body, err := productBody(w, r)
		if err != nil {
			return err
		}
		change = &domain.SpaceExternalChange{}
		for key, target := range map[string]*bool{"service_api_enabled": &change.Service, "agent_enabled": &change.Agent, "workflow_enabled": &change.Workflow, "mcp_enabled": &change.MCP} {
			v, ok := body[key]
			if !ok && key == "mcp_enabled" {
				continue
			}
			if *target, ok = httpserver.InputBool(v); !ok {
				return domain.ErrProductRequest
			}
			delete(body, key)
		}
		if v := body["personal_agent_enabled"]; v != nil {
			enabled, ok := httpserver.InputBool(v)
			if !ok {
				return domain.ErrProductRequest
			}
			change.Personal = &enabled
		}
		delete(body, "personal_agent_enabled")
		if len(body) > 0 {
			return domain.ErrProductRequest
		}
	}
	if err := a.Service.SpaceGate.Require(r.Context(), user.ID); err != nil {
		return err
	}
	subject, err := a.Service.SpaceSubject(r.Context(), user.ID, user.AccountID, r.PathValue("control_space_id"))
	if err != nil {
		return err
	}
	p, err := a.Service.Store.SpacePolicy(r.Context(), subject, change)
	return respond(w, 200, p, err)
}

func (a API) spaceTags(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	var ids []string
	if r.Method == "PUT" {
		body, err := productBody(w, r)
		if err != nil {
			return err
		}
		ids = []string{}
		if raw, exists := body["tag_ids"]; exists {
			list, ok := raw.([]any)
			if !ok || len(list) > 100 {
				return domain.ErrProductRequest
			}
			for _, v := range list {
				id, ok := v.(string)
				if !ok {
					return domain.ErrProductRequest
				}
				ids = append(ids, id)
			}
			delete(body, "tag_ids")
		}
		if len(body) != 0 {
			return domain.ErrProductRequest
		}
	}
	subject, err := a.Service.SpaceSubject(r.Context(), user.ID, user.AccountID, r.PathValue("control_space_id"))
	if err != nil {
		return err
	}
	tags, err := a.Service.Store.SpaceTags(r.Context(), subject, ids)
	return respond(w, 200, object{"data": tags}, err)
}

func (a API) updateSpace(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	body, err := productBody(w, r)
	if err != nil {
		return err
	}
	result, err := a.Service.UpdateSpace(r.Context(), user.ID, user.AccountID, r.PathValue("control_space_id"), body)
	return respond(w, 200, result, err)
}

func (a API) deleteSpace(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	if err := a.Service.SpaceGate.Require(r.Context(), user.ID); err != nil {
		return err
	}
	subject, err := a.Service.SpaceSubject(r.Context(), user.ID, user.AccountID, r.PathValue("control_space_id"))
	if err != nil {
		return err
	}
	return respond(w, 204, nil, a.Service.Store.DeleteSpace(r.Context(), subject))
}

func (a API) createSpace(w http.ResponseWriter, r *http.Request, _ identity.ConsoleSubject) error {
	actor, err := a.Service.Console(r.Context(), "", "dataset_create_and_management", false)
	if err != nil {
		return err
	}
	body, err := productBody(w, r)
	if err != nil {
		return err
	}
	result, err := a.Service.CreateProductSpace(r.Context(), actor, body)
	return respond(w, http.StatusAccepted, result, err)
}

func (a API) spaceBindings(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	var change *domain.SpaceAppBindingChange
	switch r.Method {
	case "PUT":
		body, err := productBody(w, r)
		if err != nil {
			return err
		}
		app, _ := body["app_id"].(string)
		channel, _ := body["caller_kind"].(string)
		change = &domain.SpaceAppBindingChange{App: app, Channel: channel}
	case "DELETE":
		change = &domain.SpaceAppBindingChange{App: r.PathValue("app_id"), Channel: r.PathValue("caller_kind"), Revoke: true}
	}
	if change != nil && (change.App == "" || change.Channel != "workflow" && change.Channel != "agent") {
		return domain.ErrProductRequest
	}
	ctx := r.Context()
	if err := a.Service.SpaceGate.Require(ctx, user.ID); err != nil {
		return err
	}
	subject, err := a.Service.SpaceSubject(ctx, user.ID, user.AccountID, r.PathValue("control_space_id"))
	if err != nil {
		return err
	}
	rows, err := a.Service.Store.SpaceAppBindings(ctx, subject, change)
	if err != nil {
		return err
	}
	if change == nil {
		return respond(w, 200, object{"data": rows}, nil)
	}
	if change.Revoke {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	if len(rows) != 1 {
		return domain.ErrProductOperation
	}
	return respond(w, 200, rows[0], nil)
}
