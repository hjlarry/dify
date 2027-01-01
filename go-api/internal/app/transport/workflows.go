package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) workflows(mux *http.ServeMux) {
	const path = "/apps/{app}/workflows"
	a.defaults(mux, path)
	a.handle(mux, "POST", path+"/draft/external-agent-bindings/{node}/rebind", "app_edit", false, a.rebindExternal)
	a.handle(mux, "GET", path+"/draft/call-agent-checklist", "app_edit", false, a.workflowCallChecklist)
	a.handle(mux, "POST", path+"/draft/features", "app_view_layout", false, a.settings)
	for _, pool := range []string{"environment-variables", "conversation-variables"} {
		a.handle(mux, "POST", path+"/draft/"+pool, "app_edit", false, a.settings)
		a.handle(mux, "GET", path+"/draft/"+pool, "app_view_layout", false, a.variables)
	}
	for _, suffix := range []string{"", "/draft", "/publish"} {
		a.handle(mux, "GET", path+suffix, "app_view_layout", false, a.versions)
	}
	a.handle(mux, "POST", path+"/draft", "app_view_layout", false, a.draft)
	a.handle(mux, "POST", path+"/publish", "app_release_and_version", false, a.publish)
	a.handle(mux, "POST", path+"/{version}/restore", "app_release_and_version", false, a.version)
	for _, method := range []string{"PATCH", "DELETE"} {
		a.handle(mux, method, path+"/{version}", "app_release_and_version", false, a.version)
	}
}

func (a API) versions(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	filter := domain.Selection{Version: "versions", Page: 1, Limit: 1}
	switch {
	case strings.HasSuffix(r.URL.Path, "/draft"):
		filter.Version = "draft"
	case strings.HasSuffix(r.URL.Path, "/publish"):
		filter.Version = "publish"
	default:
		q := r.URL.Query()
		var err error
		filter.Creator = q.Get("user_id")
		if filter.Creator != "" && filter.Creator != s.Account {
			return domain.ErrForbidden
		}
		if filter.Page, err = integer(q.Get("page"), 1, 99999); err != nil {
			return err
		}
		if filter.Limit, err = integer(q.Get("limit"), 10, 100); err != nil {
			return err
		}
		if q.Has("named_only") {
			if filter.NamedOnly, err = strconv.ParseBool(q.Get("named_only")); err != nil {
				return domain.ErrInvalid
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	rows, err := a.Service.Apps.Revisions(r.Context(), s, filter)
	if err != nil {
		return err
	}
	if filter.Version != "versions" {
		if len(rows) == 0 {
			httpserver.WriteJSON(w, 200, nil)
		} else {
			httpserver.WriteJSON(w, 200, rows[0])
		}
	} else {
		httpserver.WriteJSON(w, 200, domain.View{"items": rows[:min(len(rows), filter.Limit)], "page": filter.Page, "limit": filter.Limit, "has_more": len(rows) > filter.Limit})
	}
	return nil
}

func (a API) draft(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" && media != "text/plain" {
		return identity.Reject(415, "unsupported_media_type", "Unsupported media type.")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err != nil || !json.Valid(raw) {
		return domain.Invalid("Invalid JSON data")
	}
	// The editor sends text/plain unload beacons as well as JSON. Both must
	// carry the same hash and explicit opt-in to an empty canvas.
	var in domain.Draft
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || len(in.Graph) == 0 || len(in.Features) == 0 || in.Features[0] != '{' {
		return identity.Reject(422, "unprocessable_entity", "Invalid workflow draft.")
	}
	if err := a.Service.CheckExternalDraft(r.Context(), s, in.Graph); err != nil {
		return err
	}
	change, err := a.Service.Apps.SaveDraft(r.Context(), s, in)
	if err != nil {
		return err
	}
	writeChange(w, change)
	return nil
}

func writeChange(w http.ResponseWriter, c domain.Change) {
	httpserver.WriteJSON(w, 200, domain.View{"result": "success", "hash": c.Hash, "updated_at": c.Updated})
}

func (a API) publish(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var mark domain.Mark
	if r.ContentLength != 0 && !httpserver.DecodeJSON(w, r, &mark, bodyLimit) {
		return nil
	}
	change, err := a.Service.Publish(r.Context(), s, mark)
	var checks domain.CallChecklist
	if errors.As(err, &checks) {
		status, body := checks.Response(a.Service.WorkflowCallAccess(r.Context(), s, checks))
		httpserver.WriteJSON(w, status, body)
		return nil
	}
	var limit *domain.TriggerLimit
	if errors.As(err, &limit) {
		httpserver.WriteJSON(w, 403, httpserver.ErrorResponse{Code: "trigger_node_limit_exceeded", Status: 403, Message: limit.Error(), Details: map[string]any{"limit": 2, "count": limit.Count}})
		return nil
	}
	if err != nil {
		return err
	}
	out := domain.View{"result": "success", "created_at": change.Created}
	if change.Warning != nil {
		out["warning"] = *change.Warning
	}
	httpserver.WriteJSON(w, 200, out)
	return nil
}

func (a API) version(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	u, err := uuid.Parse(r.PathValue("version"))
	if err != nil {
		return domain.ErrNoVersion
	}
	id := u.String()
	switch r.Method {
	case "POST":
		result, err := a.Service.Apps.Restore(r.Context(), s, id)
		if err != nil {
			return err
		}
		writeChange(w, result)
	case "PATCH":
		var mark domain.Mark
		if !httpserver.DecodeJSON(w, r, &mark, bodyLimit) {
			return nil
		}
		if err := a.Service.Apps.MarkVersion(r.Context(), s, id, mark); err != nil {
			return err
		}
		rows, err := a.Service.Apps.Revisions(r.Context(), s, domain.Selection{Version: id, Page: 1, Limit: 1})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return domain.ErrNoVersion
		}
		httpserver.WriteJSON(w, 200, rows[0])
	case "DELETE":
		if err := a.Service.Apps.DeleteVersion(r.Context(), s, id); err != nil {
			return err
		}
		w.WriteHeader(204)
	}
	return nil
}

func (a API) settings(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var in struct {
		Features     json.RawMessage   `json:"features"`
		Conversation *domain.Variables `json:"conversation_variables"`
		domain.PatchVariables
		Patch bool `json:"patch"`
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	var edit domain.DraftEdit
	switch {
	case strings.HasSuffix(r.URL.Path, "/features"):
		if len(in.Features) == 0 {
			return domain.ErrInvalid
		}
		edit.Features = in.Features
	case strings.HasSuffix(r.URL.Path, "/conversation-variables"):
		if in.Conversation == nil {
			return domain.ErrInvalid
		}
		edit.Conversation = in.Conversation
	default:
		if in.Upserts == nil {
			return domain.ErrInvalid
		}
		edit.Environment = &in.PatchVariables
		edit.Replace = !in.Patch
	}
	if err := a.Service.Apps.EditDraft(r.Context(), s, edit); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
	return nil
}

func (a API) variables(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasSuffix(r.URL.Path, "/conversation-variables") {
		items, err := a.Service.Apps.DebugConversation(r.Context(), s)
		if err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, domain.View{"items": items})
		return nil
	}
	rows, err := a.Service.Apps.Revisions(r.Context(), s, domain.Selection{Page: 1, Limit: 1, Version: "draft"})
	if err != nil {
		return err
	}
	items := []domain.View{}
	for _, v := range rows[0].Environment {
		items = append(items, domain.View{"id": v.ID, "name": v.Name, "description": v.Description, "selector": []string{"env", v.Name},
			"type": "env", "value_type": v.Type, "value": v.Value, "edited": false, "visible": true, "editable": true})
	}
	httpserver.WriteJSON(w, 200, domain.View{"items": items})
	return nil
}

func (a API) rebindExternal(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	in := domain.ExternalRebind{Matching: true}
	if err := externalPayload(w, r, &in); err != nil {
		return err
	}
	if uuid.Validate(in.Target) != nil || in.Hash == "" || len(in.Hash) > 255 {
		return domain.ErrExternalInput
	}
	sc.Agent = in.Target
	if _, err := a.Service.ExternalAccess(r.Context(), sc, false, false); err != nil {
		return err
	}
	result, err := a.Service.Apps.RebindExternal(r.Context(), sc, r.PathValue("node"), in)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}
