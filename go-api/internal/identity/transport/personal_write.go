package transport

import (
	"encoding/json"
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func tokenScopes(resource, workspace json.RawMessage, creating bool) (*domain.PersonalScopes, bool) {
	if !creating {
		noR, noW := resource == nil || string(resource) == "null", workspace == nil || string(workspace) == "null"
		if noR || noW {
			return nil, noR && noW
		}
	}
	// Missing scopes default to all on creation. Explicit null, misspelled
	// modes and malformed arrays must never widen the requested authority.
	mode := "all"
	res := &struct {
		Mode      *string              `json:"mode"`
		Resources []domain.PersonalRef `json:"resources"`
	}{Mode: &mode, Resources: []domain.PersonalRef{}}
	wsMode := "all"
	ws := &struct {
		Mode       *string  `json:"mode"`
		Workspaces []string `json:"workspace_ids"`
	}{Mode: &wsMode, Workspaces: []string{}}
	if resource != nil && json.Unmarshal(resource, &res) != nil || workspace != nil && json.Unmarshal(workspace, &ws) != nil {
		return nil, false
	}
	if res == nil || ws == nil || res.Resources == nil || ws.Workspaces == nil || res.Mode == nil || ws.Mode == nil {
		return nil, false
	}
	for _, m := range []string{*res.Mode, *ws.Mode} {
		if m != "all" && m != "selected" && m != "none" {
			return nil, false
		}
	}
	for _, r := range res.Resources {
		if (r.Kind != "app" && r.Kind != "dataset" && r.Kind != "app_deployment") || uuid.Validate(r.ID) != nil {
			return nil, false
		}
	}
	for _, id := range ws.Workspaces {
		if uuid.Validate(id) != nil {
			return nil, false
		}
	}
	return &domain.PersonalScopes{ResourceMode: *res.Mode, Resources: res.Resources, WorkspaceMode: *ws.Mode, Workspaces: ws.Workspaces}, true
}

func (c Console) writePersonal(w http.ResponseWriter, r *http.Request, account, id string) {
	var body map[string]json.RawMessage
	if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
		return
	}
	creating := id == ""
	for field := range body {
		if field != "name" && field != "resource_scope" && field != "workspace_scope" && !(creating && field == "expiration") && !(!creating && field == "version") {
			invalid(w, "Unexpected personal access token field.")
			return
		}
	}
	var change domain.PersonalChange
	if body["name"] == nil {
		httpserver.MissingFields(w, "name")
		return
	}
	if json.Unmarshal(body["name"], &change.Name) != nil || change.Name == "" || utf8.RuneCountInString(change.Name) > 255 {
		invalid(w, "Invalid name.")
		return
	}
	scopes, ok := tokenScopes(body["resource_scope"], body["workspace_scope"], creating)
	if !ok {
		invalid(w, "Invalid personal access token scopes.")
		return
	}
	change.Scopes = scopes
	if !creating {
		if json.Unmarshal(body["version"], &change.Version) != nil || change.Version < 1 {
			invalid(w, "Invalid version.")
			return
		}
		detail, err := c.Auth.UpdatePersonal(r.Context(), account, id, change)
		respond(w, detail, err)
		return
	}
	expiry := "90_days"
	if raw := body["expiration"]; raw != nil && (string(raw) == "null" || json.Unmarshal(raw, &expiry) != nil) {
		invalid(w, "Invalid expiration.")
		return
	}
	days, ok := map[string]int{"30_days": 30, "90_days": 90, "180_days": 180, "365_days": 365, "never": 0}[expiry]
	if !ok {
		invalid(w, "Invalid expiration.")
		return
	}
	var key *string
	if keys := r.Header.Values("Idempotency-Key"); len(keys) > 0 {
		if len(keys) != 1 {
			invalid(w, "Expected one Idempotency-Key.")
			return
		}
		key = &keys[0]
	}
	created, err := c.Auth.CreatePersonal(r.Context(), account, change, days, key)
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 201, created)
}
