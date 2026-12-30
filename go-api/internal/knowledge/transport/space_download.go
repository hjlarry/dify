package transport

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func (a API) spaceDocumentDownload(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	file, body, err := a.Service.OpenSpaceDocument(r.Context(), t, r.PathValue("document_id"))
	if err != nil {
		return err
	}
	defer body.Close()
	mime := file.ContentType
	if mime == "" {
		mime = "application/octet-stream"
	}
	name := strings.ReplaceAll(url.QueryEscape(file.Filename), "+", "%20")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+name)
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", strconv.FormatInt(file.Size, 10))
	w.Header().Set("ETag", strconv.Quote(file.Checksum))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(200)
	_, _ = io.CopyN(w, body, file.Size)
	return nil
}

func (a API) spaceDocumentArchive(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	raw, err := productBody(w, r)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "knowledge-documents-*.zip")
	if err != nil {
		return domain.ErrDocumentObjectStorage
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = a.Service.ArchiveSpaceDocuments(r.Context(), t, raw, f); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return domain.ErrDocumentObjectStorage
	}
	w.Header().Set("Content-Disposition", "attachment; filename=knowledge-documents.zip")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "knowledge-documents.zip", info.ModTime(), f)
	return nil
}
