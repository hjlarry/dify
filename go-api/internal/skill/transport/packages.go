package transport

import (
	"bytes"
	"errors"
	"mime"
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func (a API) importPackage(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	_, _, data, err := uploadPart(w, r, a.Store.Limits.Archive)
	if err != nil {
		var failure *domain.Failure
		if errors.As(err, &failure) && failure.Code == "no_file_uploaded" {
			return domain.Fail("invalid_request", "file is required")
		}
		return err
	}
	out, err := a.Store.Import(r.Context(), sc, data)
	return send(w, 201, out, err)
}

func sendFile(w http.ResponseWriter, r *http.Request, name, typ string, attachment bool, data []byte) {
	disposition := "inline"
	if attachment {
		disposition = "attachment"
	}
	if media, _, err := mime.ParseMediaType(typ); err == nil {
		typ = media
	} else {
		typ = "application/octet-stream"
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

func (a API) exportDraft(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	name, data, err := a.Store.ExportDraft(r.Context(), sc, r.PathValue("skill_id"))
	if err != nil {
		return err
	}
	sendFile(w, r, name, "application/zip", true, data)
	return nil
}
