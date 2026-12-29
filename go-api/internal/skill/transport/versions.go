package transport

import (
	"net/http"
	"path"

	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func (a API) publish(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var in domain.VersionEdit
	if err := decode(w, r, &in, 1<<20); err != nil {
		return err
	}
	out, err := a.Store.Publish(r.Context(), sc, r.PathValue("skill_id"), in)
	return send(w, 200, out, err)
}

func (a API) restore(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var in struct {
		domain.VersionEdit
		ID *string `json:"version_id"`
	}
	if err := decode(w, r, &in, 1<<20); err != nil {
		return err
	}
	if in.ID == nil {
		return domain.Fail("invalid_request", "version_id is required")
	}
	if err := in.Normalize(); err != nil {
		return err
	}
	out, err := a.Store.Restore(r.Context(), sc, r.PathValue("skill_id"), *in.ID)
	return send(w, 200, out, err)
}

func (a API) versions(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	out, err := a.Store.Versions(r.Context(), sc, r.PathValue("skill_id"))
	return send(w, 200, map[string]any{"data": out}, err)
}

func (a API) version(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx, id, vid := r.Context(), r.PathValue("skill_id"), r.PathValue("version_id")
	switch r.Method {
	case http.MethodDelete:
		out, err := a.Store.DeleteVersion(ctx, sc, id, vid)
		return send(w, 200, out, err)
	case http.MethodPatch:
		var in domain.VersionEdit
		if err := decode(w, r, &in, 1<<20); err != nil {
			return err
		}
		out, err := a.Store.EditVersion(ctx, sc, id, vid, in)
		return send(w, 200, out, err)
	default:
		out, err := a.Store.Version(ctx, sc, id, vid)
		return send(w, 200, out, err)
	}
}

func (a API) content(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	q := r.URL.Query()
	if !q.Has("path") {
		return domain.Fail("invalid_request", "path is required")
	}
	f, err := a.Store.Content(r.Context(), sc, r.PathValue("skill_id"), q.Get("version_id"), q.Get("path"))
	if err != nil {
		return err
	}
	if path.Base(r.URL.Path) == "preview" {
		if f.Content == nil {
			return &domain.Failure{Status: 415, Code: "skill_file_preview_unsupported", Message: "skill file is not text-previewable"}
		}
		return send(w, 200, f, nil)
	}
	sendFile(w, r, path.Base(f.Path), f.Mime, q.Get("download") == "1", f.Payload)
	return nil
}
