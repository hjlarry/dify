package transport

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) registerArchives(mux *http.ServeMux) {
	const root = "/workflow-run-archives"
	a.handle(mux, "GET", root, "", false, a.archives)
	a.handle(mux, "DELETE", root+"/{year}/{month}", "", false, a.archives)
	a.handle(mux, "POST", root+"/downloads", "", false, a.archives)
	a.handle(mux, "GET", root+"/downloads/{download}", "", false, a.archives)
	a.handle(mux, "GET", root+"/downloads/{download}/file", "", false, a.archives)
}

func (a API) archives(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	remove := r.Method == http.MethodDelete
	if err := a.Service.ArchiveAccess(ctx, remove); err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "GET" || r.Method == "HEAD" {
		if id := r.PathValue("download"); id != "" {
			file := strings.HasSuffix(r.Pattern, "/file")
			task, url, err := a.Service.ArchiveDownload(ctx, sc, id, file)
			if err != nil {
				return err
			}
			if file {
				http.Redirect(w, r, url, http.StatusFound)
			} else {
				httpserver.WriteJSON(w, 200, task)
			}
			return nil
		}
		list, err := a.Service.MonthlyArchives(ctx, sc)
		if err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, list)
		return nil
	}
	var p archive.Period
	if remove {
		p.Year, _ = strconv.Atoi(r.PathValue("year"))
		p.Month, _ = strconv.Atoi(r.PathValue("month"))
	} else {
		var in struct {
			Year  json.Number `json:"year"`
			Month json.Number `json:"month"`
		}
		if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
			return nil
		}
		p.Year, _ = strconv.Atoi(in.Year.String())
		p.Month, _ = strconv.Atoi(in.Month.String())
	}
	if !p.Valid() {
		return identity.Reject(400, "bad_request", "Invalid workflow run archive month.")
	}
	var result any
	var err error
	if remove {
		result, err = a.Service.DeleteArchive(ctx, sc, p)
	} else {
		result, err = a.Service.CreateArchiveDownload(ctx, sc, p)
	}
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, http.StatusAccepted, result)
	return nil
}
