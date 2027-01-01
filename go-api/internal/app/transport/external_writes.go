package transport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) externalWrites(mux *http.ServeMux) {
	a.handle(mux, "POST", "/external-agents/verify", "", false, a.verifyExternal)
	a.handle(mux, "POST", "/external-agents", "", false, a.saveExternal)
	a.handle(mux, "PUT", "/external-agents/{agent}/connection", "", false, a.saveExternal)
	for kind, method := range map[string]string{"info": "PATCH", "enabled": "PUT", "tracing": "PUT", "delete": "DELETE"} {
		path := "/external-agents/{agent}"
		if kind != "delete" {
			path += "/" + kind
		}
		a.handle(mux, method, path, "", false, a.changeExternal(kind))
	}
}

func externalPayload(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		return domain.ErrExternalInput
	}
	return nil
}

func (a API) verifyExternal(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if !a.Service.Auth.Config.ExternalAgents.Enabled {
		return domain.ErrExternalDisabled
	}
	var in domain.ExternalVerify
	if err := externalPayload(w, r, &in); err != nil {
		return err
	}
	proof, err := a.Service.VerifyExternal(r.Context(), sc, in)
	var failure *domain.ExternalVerificationError
	if errors.As(err, &failure) {
		httpserver.WriteJSON(w, 400, domain.View{"status": 400, "code": "verification_failed", "message": failure.Error(), "details": failure})
		return nil
	}
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, proof)
	return nil
}

func (a API) saveExternal(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	if sc.Agent == "" && !a.Service.Auth.Config.ExternalAgents.Enabled {
		return domain.ErrExternalDisabled
	}
	var save domain.ExternalSave
	if err := externalPayload(w, r, &save); err != nil {
		return err
	}
	op, err := a.Service.SaveExternal(r.Context(), sc, save)
	if err != nil {
		return err
	}
	status := 200
	if sc.Agent == "" {
		status = 201
	}
	httpserver.WriteJSON(w, status, op)
	return nil
}

func (a API) changeExternal(kind string) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		sc.Agent = r.PathValue("agent")
		change := domain.ExternalChange{Kind: kind}
		switch kind {
		case "info":
			var in struct {
				Revision int            `json:"expected_revision"`
				Changes  map[string]any `json:"changes"`
			}
			if err := externalPayload(w, r, &in); err != nil {
				return err
			}
			change.Revision, change.Changes = in.Revision, in.Changes
		case "enabled", "tracing":
			var in struct {
				Enabled *bool `json:"enabled"`
			}
			if err := externalPayload(w, r, &in); err != nil {
				return err
			}
			if in.Enabled == nil {
				return domain.ErrExternalInput
			}
			change.Enabled = *in.Enabled
		}
		item, err := a.Service.ChangeExternal(r.Context(), sc, change)
		if err != nil {
			return err
		}
		if kind == "delete" {
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		if err = a.externalIcons(r, sc.Tenant, []domain.View{item}); err != nil {
			return err
		}
		httpserver.WriteJSON(w, http.StatusOK, item)
		return nil
	}
}

func (a API) externalIcons(r *http.Request, tenant string, items []domain.View) error {
	images := make([]domain.View, 0, len(items))
	for _, item := range items {
		item["icon_url"] = nil
		if item["icon_type"] != "image" {
			continue
		}
		id, _ := item["icon"].(string)
		eligible, err := a.Service.Apps.ExternalIcon(r.Context(), tenant, id)
		if err != nil {
			return err
		}
		if eligible {
			images = append(images, item)
		}
	}
	return a.prepareIcons(r, tenant, images)
}
