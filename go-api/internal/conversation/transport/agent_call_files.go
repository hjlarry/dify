package transport

import (
	"errors"
	"mime"
	"net/http"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func callFileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, crypto.ErrTicketExpired):
		httpserver.WriteError(w, 410, "gone", "link_expired")
	case errors.Is(err, run.ErrMaterialSize):
		httpserver.WriteError(w, 413, "request_entity_too_large", "material_size_exceeded")
	case errors.Is(err, run.ErrMaterialType):
		httpserver.WriteError(w, 415, "unsupported_media_type", "material_type_not_supported")
	case errors.Is(err, run.CallError("file_deleted")), errors.Is(err, run.ErrMaterialMissing):
		httpserver.WriteError(w, 404, "not_found", "file_deleted")
	case errors.Is(err, run.CallError("invalid_filename")):
		httpserver.WriteError(w, 400, "bad_request", "invalid_filename")
	case errors.Is(err, run.ErrMaterialReference):
		httpserver.WriteError(w, 400, "bad_request", "invalid_material_reference")
	case errors.Is(err, domain.ErrInvalid):
		httpserver.WriteError(w, 400, "bad_request", "The browser (or proxy) sent a request that this server could not understand.")
	default:
		httpserver.WriteError(w, 403, "forbidden", "permission_denied")
	}
}

func (a API) uploadCallFile(w http.ResponseWriter, r *http.Request) {
	tickets := r.URL.Query()["ticket"]
	if len(tickets) != 1 || tickets[0] == "" {
		callFileError(w, domain.ErrInvalid)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, a.Service.PluginUploadLimit()+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		callFileError(w, domain.ErrInvalid)
		return
	}
	for {
		part, err := reader.NextPart()
		if err != nil {
			callFileError(w, domain.ErrInvalid)
			return
		}
		if part.FormName() != "file" {
			continue
		}
		media, _, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil || part.FileName() == "" {
			callFileError(w, domain.ErrInvalid)
			return
		}
		data, err := a.Service.UploadCallFile(r.Context(), tickets[0], part.FileName(), media, part)
		if err != nil {
			callFileError(w, err)
			return
		}
		httpserver.WriteJSON(w, 201, data)
		return
	}
}

func (a API) downloadCallFile(w http.ResponseWriter, r *http.Request) {
	tickets := r.URL.Query()["ticket"]
	if len(tickets) != 1 {
		callFileError(w, domain.ErrFileAccess)
		return
	}
	name, data, err := a.Service.DownloadCallFile(r.Context(), tickets[0])
	if err != nil {
		callFileError(w, err)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}
