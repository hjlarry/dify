package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"net/http"
)

func (a API) lifecycle(mux *http.ServeMux) {
	a.handle(mux, "GET", console+"/{dataset}/auto-disable-logs", "dataset_readonly", false, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		records, err := a.Service.AutoDisabled(r.Context(), s)
		return respond(w, 200, records, err)
	})
	a.handle(mux, "GET", console+doc+"/summary-status", "dataset_readonly", false, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		detail, err := a.Service.Store.SummaryStatus(r.Context(), s, r.PathValue("document"))
		return respond(w, 200, detail, err)
	})
	a.handle(mux, "POST", console+docs+"/generate-summary", "dataset_edit", false, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		var body struct {
			Documents []string `json:"document_list"`
		}
		if !httpserver.DecodeJSON(w, r, &body, maxBody) {
			return nil
		}
		return success(w, a.Service.Store.GenerateSummary(r.Context(), s, body.Documents))
	})
	for path, kind := range map[string]string{"/{dataset}/notion/sync": "notion_import", doc + "/notion/sync": "notion_import", doc + "/website-sync": "website_crawl"} {
		a.handle(mux, "GET", console+path, "dataset_edit", false, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
			return success(w, a.Service.SyncSources(r.Context(), s, r.PathValue("document"), kind))
		})
	}
	a.both(mux, "DELETE", doc, "dataset_delete_file", a.deleteDocuments)
	a.handle(mux, "DELETE", console+docs, "dataset_delete_file", false, a.deleteDocuments)
	a.handle(mux, "PATCH", service+docs+"/status/{action}", "", false, a.documentStatus)
	a.handle(mux, "PATCH", console+docs+"/status/{action}/batch", "dataset_edit", false, a.consoleStorage(false, a.documentStatus))
	for _, mode := range []string{"pause", "resume"} {
		a.handle(mux, "PATCH", console+doc+"/processing/"+mode, "dataset_edit", false, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
			change := domain.DocumentAction{Action: mode, IDs: []string{r.PathValue("document")}, Single: true}
			return respond(w, 204, nil, a.Service.Store.ChangeDocuments(r.Context(), s, change))
		})
	}
	a.handle(mux, "POST", console+"/{dataset}/retry", "dataset_edit", false, a.documentStatus)
	a.handle(mux, "PUT", console+doc+"/metadata", "dataset_edit", false, a.typedMetadata)
}

func (a API) typedMetadata(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var m domain.TypedMetadata
	if !httpserver.DecodeJSON(w, r, &m, maxBody) {
		return nil
	}
	err := a.Service.Store.TypedMetadata(r.Context(), s, r.PathValue("document"), m)
	return respond(w, 200, object{"result": "success", "message": "Document metadata updated."}, err)
}

func (a API) deleteDocuments(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	change := domain.DocumentAction{Action: "delete", IDs: r.URL.Query()["document_id"]}
	if id := r.PathValue("document"); id != "" {
		change.IDs, change.Single = []string{id}, true
	}
	return respond(w, 204, nil, a.Service.Store.ChangeDocuments(r.Context(), s, change))
}
func (a API) documentStatus(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	change := domain.DocumentAction{Action: r.PathValue("action"), IDs: r.URL.Query()["document_id"]}
	if s.Service() || r.Method == "POST" {
		var body struct {
			IDs []string `json:"document_ids"`
		}
		if !httpserver.DecodeJSON(w, r, &body, maxBody) {
			return nil
		}
		change.IDs = body.IDs
	}
	if r.Method == "POST" {
		change.Action = "retry"
		return respond(w, 204, nil, a.Service.Store.ChangeDocuments(r.Context(), s, change))
	}
	switch change.Action {
	case "enable", "disable", "archive", "un_archive":
	default:
		return domain.InvalidAction("Invalid action: " + change.Action)
	}
	return success(w, a.Service.Store.ChangeDocuments(r.Context(), s, change))
}
