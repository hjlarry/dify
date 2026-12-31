package transport

import (
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const docs = "/{dataset}/documents"
const doc = docs + "/{document}"

func (a API) documents(mux *http.ServeMux) {
	a.imports(mux)
	a.lifecycle(mux)
	const read = "dataset_readonly"
	a.both(mux, "GET", docs, read, a.listDocuments)
	a.both(mux, "GET", doc, read, a.getDocument)
	a.both(mux, "GET", doc+"/download", "dataset_document_download", a.download)
	a.both(mux, "POST", docs+"/download-zip", "dataset_document_download", a.archive)
	a.handle(mux, "GET", console+"/process-rule", "", false, a.rule)
	for _, suffix := range []string{"/{dataset}/indexing-status", "/{dataset}/batch/{batch}/indexing-status", doc + "/indexing-status", "/{dataset}/error-docs"} {
		a.handle(mux, "GET", console+suffix, read, false, a.progress)
	}
	a.handle(mux, "GET", service+docs+"/{batch}/indexing-status", "", false, a.progress)
}

func (a API) listDocuments(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	f, err := pageFilter(r, 20, 100)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	filter := domain.DocumentFilter{FilterPage: f, Status: q.Get("status")}
	if s.Service() {
		switch filter.Status {
		case "", "available", "queuing", "indexing", "disabled", "archived", "paused", "error":
		default:
			return domain.Invalid("Invalid document status.")
		}
	} else {
		filter.Sort = q.Get("sort")
		filter.Fetch = slices.Contains([]string{"yes", "true", "t", "y", "1"}, strings.ToLower(q.Get("fetch")))
	}
	out, err := a.Service.Store.Documents(r.Context(), s, filter)
	return respond(w, 200, out, err)
}
func (a API) getDocument(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	query := r.URL.Query()
	field := "all"
	if query.Has("metadata") {
		field = query.Get("metadata")
		if field != "all" && field != "only" && field != "without" {
			return identity.Reject(400, "invalid_metadata", "Invalid metadata value: "+field)
		}
	}
	out, err := a.Service.Store.Document(r.Context(), s, r.PathValue("document"), field)
	return respond(w, 200, out, err)
}
func (a API) rule(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	out, err := a.Service.Rule(r.Context(), s, r.URL.Query().Get("document_id"))
	return respond(w, 200, out, err)
}
func (a API) progress(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	id := r.PathValue("document")
	out, err := a.Service.Store.Progress(r.Context(), s, id, r.PathValue("batch"))
	if err != nil {
		return err
	}
	if id != "" {
		return respond(w, 200, out[0], nil)
	}
	if strings.HasSuffix(r.URL.Path, "/error-docs") {
		rows := slices.DeleteFunc(out, func(row object) bool { return row["indexing_status"] != "error" && row["indexing_status"] != "paused" })
		for _, row := range rows {
			row["total_segments"], row["completed_segments"] = nil, nil
		}
		return respond(w, 200, object{"data": rows, "total": len(rows)}, nil)
	}
	return respond(w, 200, object{"data": out}, nil)
}
func (a API) download(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	file, err := a.Service.SourceFile(r.Context(), s, r.PathValue("document"))
	if err != nil {
		return err
	}
	u, err := a.Service.Files.URL(file.ID, "file", true)
	return respond(w, 200, object{"url": u}, err)
}
func (a API) archive(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	if !s.Service() && s.Role == "normal" {
		return domain.ErrForbidden
	}
	var body struct {
		IDs []string `json:"document_ids"`
	}
	if !httpserver.DecodeJSON(w, r, &body, maxBody) {
		return nil
	}
	f, err := os.CreateTemp("", "dify-documents-*.zip")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
	if err = a.Service.Archive(r.Context(), s, body.IDs, f); err != nil {
		return err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename="+strings.ReplaceAll(uuid.NewString(), "-", "")+".zip")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
	return nil
}
