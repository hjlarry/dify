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
	defer func() { _ = body.Close() }()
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
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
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
func (a API) spaceManifest(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	base := strings.TrimRight(strings.TrimSpace(a.Service.Auth.Config.ConsoleAPIURL), "/")
	if !strings.HasSuffix(base, "/console/api") {
		base += "/console/api"
	}
	doc := r.PathValue("document_id")
	escape := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	prefix := base + "/knowledge-fs/spaces/" + escape(t.Control) + "/documents/" + escape(doc) + "/multimodal/"
	out, err := a.Service.SpaceManifest(r.Context(), t, doc, func(id, variant string) string {
		link := prefix + escape(id) + "/asset"
		if variant != "" {
			link += "?variant=" + url.QueryEscape(variant)
		}
		return link
	})
	return respond(w, 200, out, err)
}

func (a API) spaceMedia(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	id, ok := strings.CutSuffix(r.PathValue("item"), "/asset")
	if !ok || id == "" {
		return domain.ErrMultimodalMissing
	}
	q, err := usecase.ProductQuery("DocumentMultimodalAssetQuery", queryObject(r))
	if err != nil {
		return err
	}
	media, body, err := a.Service.OpenSpaceMedia(r.Context(), t, r.PathValue("document_id"), id, q["variant"])
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	h := w.Header()
	switch media.ContentType {
	case "image/gif", "image/jpeg", "image/png", "image/webp":
		h.Set("Content-Type", media.ContentType)
		h.Set("Content-Disposition", "inline")
	default:
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", "attachment")
	}
	h.Set("Content-Length", strconv.FormatInt(media.Size, 10))
	h.Set("Cache-Control", "private, max-age=300")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("ETag", strconv.Quote(media.Checksum))
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(200)
	_, _ = io.CopyN(w, body, media.Size)
	return nil
}
