package transport

import (
	"errors"
	"io"
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) exportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /files/log-exports/{kind}/{task}", a.downloadLogFile)
	for kind, path := range map[string]string{
		"conversation": "/apps/{app}/conversation-log-exports",
		"workflow":     "/apps/{app}/workflow-log-exports",
		"agent":        "/agent/{agent}/log-exports",
	} {
		a.handle(mux, "GET", path+"/preview", "", false, exportAction(kind, a.previewExport))
		a.handle(mux, "POST", path, "", false, exportAction(kind, a.createExport))
		a.handle(mux, "GET", path+"/latest", "", false, exportAction(kind, a.latestExport))
		a.handle(mux, "GET", path+"/{task}", "", false, exportAction(kind, a.exportStatus))
		a.handle(mux, "PUT", path+"/{task}", "", false, exportAction(kind, a.exportStatus))
		a.handle(mux, "POST", path+"/{task}/cancel", "", false, exportAction(kind, a.cancelExport))
		a.handle(mux, "POST", path+"/{task}/download-url", "", false, exportAction(kind, a.issueExportLink))
	}
}

type exportHandler func(http.ResponseWriter, *http.Request, domain.Scope, string, string, string) error

func exportAction(kind string, fn exportHandler) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		name := "app"
		if kind == "agent" {
			name = "agent"
		}
		target, err := uuid.Parse(r.PathValue(name))
		if err != nil {
			return domain.ErrMissing
		}
		id := ""
		if raw := r.PathValue("task"); raw != "" {
			t, err := uuid.Parse(raw)
			if err != nil {
				return exportError(kind, domain.ErrExportMissing)
			}
			id = t.String()
		}
		return exportError(kind, fn(w, r, sc, kind, target.String(), id))
	}
}

func exportError(kind string, err error) error {
	if err == nil {
		return nil
	}
	label := map[string]string{"agent": "Agent", "workflow": "Workflow", "conversation": "Conversation"}[kind]
	switch {
	case errors.Is(err, domain.ErrExportBusy):
		return identity.Reject(429, "log_export_limit_reached", "There is already an active log export for this requester and app.")
	case errors.Is(err, domain.ErrExportCancel):
		return identity.Reject(409, "log_export_task_not_cancelable", "Only queued log export tasks can be canceled.")
	case errors.Is(err, domain.ErrExportMissing):
		return identity.Reject(404, kind+"_log_export_task_not_found", label+" log export task not found.")
	case errors.Is(err, domain.ErrExportFile):
		return identity.Reject(404, kind+"_log_export_file_not_found", label+" log export file not found.")
	case errors.Is(err, domain.ErrExportNotReady):
		if kind == "conversation" {
			label = kind
		}
		return identity.Reject(409, kind+"_log_export_task_not_ready", "The "+label+" log export is not ready for download.")
	}
	return err
}

func (a API) issueExportLink(w http.ResponseWriter, r *http.Request, sc domain.Scope, kind, target, id string) error {
	workspace := ""
	q := r.URL.Query()
	if q.Has("workspace_id") {
		v, err := uuid.Parse(q.Get("workspace_id"))
		if err != nil {
			return domain.Invalid("Invalid workspace ID.")
		}
		workspace = v.String()
	}
	link, err := a.Service.ExportLink(r.Context(), sc, workspace, kind, target, id)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, 200, link)
	return nil
}

func (a API) downloadLogFile(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	task, e := uuid.Parse(r.PathValue("task"))
	if e != nil || kind != "conversation" && kind != "agent" && kind != "workflow" {
		httpserver.WriteError(w, 404, "not_found", "Log export file not found.")
		return
	}
	q := r.URL.Query()
	tenant, e := uuid.Parse(q.Get("workspace_id"))
	target, e2 := uuid.Parse(q.Get("app_id"))
	if e != nil || e2 != nil || q.Get("expires") == "" || q.Get("nonce") == "" || q.Get("sign") == "" {
		fail(w, domain.ErrExportScope)
		return
	}
	file := domain.ExportFile{Kind: kind, Tenant: tenant.String(), Target: target.String(), Task: task.String()}
	stream, err := a.Service.OpenExport(r.Context(), file, q.Get("expires"), q.Get("nonce"), q.Get("sign"))
	if err != nil {
		if errors.Is(err, domain.ErrExportMissing) || errors.Is(err, domain.ErrExportFile) || errors.Is(err, domain.ErrExportNotReady) {
			httpserver.WriteError(w, 404, "not_found", "Log export file not found.")
		} else {
			fail(w, err)
		}
		return
	}
	defer func() { _ = stream.Close() }()
	w.Header().Set("Content-Type", domain.LogCSVContentType)
	w.Header().Set("Content-Disposition", "attachment; filename="+file.Filename())
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if _, err = io.Copy(w, stream); err != nil {
		panic(http.ErrAbortHandler)
	}
}
