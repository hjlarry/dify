package transport

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) configWrites(mux *http.ServeMux, base string) {
	for _, part := range []string{"/files", "/files/batch", "/skills/upload"} {
		mux.HandleFunc("POST "+base+part, a.Required(a.attachConfig))
	}
	for _, part := range []string{"/files/{name}", "/skills/{name}"} {
		mux.HandleFunc("DELETE "+base+part, a.Required(a.removeConfig))
	}
}

func (a API) editableConfig(r *http.Request) (domain.AgentConfigTarget, error) {
	t, err := a.configTarget(r)
	if err == nil && t.Kind == "snapshot" {
		if _, err = a.Service.Store.AgentConfig(r.Context(), t); err == nil {
			err = domain.ErrAssetReadOnly
		}
	}
	return t, err
}

func (a API) attachConfig(w http.ResponseWriter, r *http.Request) {
	t, err := a.editableConfig(r)
	if err != nil {
		reject(w, err)
		return
	}
	result := fields{"config_version": t.VersionInfo()}
	if strings.HasSuffix(r.URL.Path, "/skills/upload") {
		limit := int64(a.Service.Workflows.Knowledge.Files.Limits.Skill) << 20
		name, data, err := configArchive(w, r, limit)
		if err != nil {
			reject(w, err)
			return
		}
		item, err := a.Service.AttachConfigSkill(r.Context(), t, name, data)
		if err != nil {
			reject(w, err)
			return
		}
		result["skill"] = item
	} else {
		var body struct {
			One  *string  `json:"upload_file_id"`
			Many []string `json:"upload_file_ids"`
		}
		if !httpserver.DecodeJSON(w, r, &body, 1<<20) {
			return
		}
		batch := strings.HasSuffix(r.URL.Path, "/batch")
		if batch {
			for _, id := range body.Many {
				if uuid.Validate(id) != nil {
					reject(w, domain.ErrInvalid)
					return
				}
			}
		} else {
			if body.One == nil {
				reject(w, domain.ErrInvalid)
				return
			}
			body.Many = []string{*body.One}
		}
		items, err := a.Service.AttachConfigFiles(r.Context(), t, body.Many)
		if err != nil {
			reject(w, err)
			return
		}
		if batch {
			result["files"] = items
		} else {
			result["file"] = items[0]
		}
	}
	httpserver.WriteJSON(w, 201, result)
}

func configArchive(w http.ResponseWriter, r *http.Request, limit int64) (string, []byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, limit+(1<<20))
	missing := identity.Reject(400, "no_file", "no skill file uploaded")
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return "", nil, identity.Reject(400, "archive_too_large", "skill archive is too large")
		}
		return "", nil, missing
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		return "", nil, missing
	}
	if len(files) > 1 || len(r.MultipartForm.File) > 1 {
		return "", nil, identity.Reject(400, "too_many_files", "only one skill file is allowed")
	}
	file, err := files[0].Open()
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	return files[0].Filename, data, err
}

func (a API) removeConfig(w http.ResponseWriter, r *http.Request) {
	t, err := a.editableConfig(r)
	if err != nil {
		reject(w, err)
		return
	}
	name := r.PathValue("name")
	if err = a.Service.RemoveConfigAsset(r.Context(), t, name, strings.HasSuffix(r.Pattern, "/skills/{name}")); err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, fields{"result": "success", "removed_names": []string{name}})
}
