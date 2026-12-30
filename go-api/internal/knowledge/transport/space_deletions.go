package transport

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func (a API) registerSpaceDeletions(mux *http.ServeMux) {
	for _, route := range []struct {
		path, resource, operation, model string
		bulk                             bool
	}{
		{"/sources/{source_id}", "source_id", "deleteSource", "SourceDeletePayload", false},
		{"/documents/{document_id}", "document_id", "deleteDocument", "DocumentDeletePayload", false},
		{"/logical-documents/{document_id}", "document_id", "deleteLogicalDocument", "LogicalDocumentDeletePayload", false},
		{"/documents/bulk", "", "bulkDeleteDocuments", "BulkDocumentDeletePayload", true},
		{"/logical-documents/bulk", "", "bulkDeleteLogicalDocuments", "BulkLogicalDocumentDeletePayload", true},
	} {
		cmd := usecase.ProductWrite{Operation: route.operation, Input: route.model, Reply: "DurableDeletionAcceptedResponse", Idempotent: true}
		if route.bulk {
			cmd.Reply = "BulkDeletionAcceptedResponse"
		}
		action := a.requestDeletion(route.resource, cmd)
		mux.HandleFunc("DELETE "+productSpace+route.path, a.consoleProduct(action, true))
		if route.operation != "bulkDeleteLogicalDocuments" {
			mux.HandleFunc("DELETE "+serviceSpace+route.path, a.serviceProduct(action))
		}
	}
	job := serviceSpace + "/deletion-jobs/{job_id}"
	mux.HandleFunc("GET "+job, a.serviceProduct(a.productRead("getDeletionJob", "job_id", "", "DurableDeletionJobResponse")))
	mux.HandleFunc("POST "+job+"/retry", a.serviceProduct(a.productWrite("job_id", 200, usecase.ProductWrite{Operation: "retryDeletionJob", Reply: "DurableDeletionJobResponse", Idempotent: true})))
	mux.HandleFunc("GET "+serviceSpace+"/deletion-batches/{batch_id}", a.serviceProduct(a.deletionBatch))
}

func (a API) requestDeletion(resource string, cmd usecase.ProductWrite) productAction {
	return func(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
		call := domain.ProductCall{Idempotency: r.Header.Get("Idempotency-Key")}
		if cmd.Operation == "deleteSource" {
			q, err := usecase.ProductQuery("SourceDeleteQuery", queryObject(r))
			if err != nil {
				return err
			}
			call.Query = q
		}
		raw, err := productBody(w, r)
		if err != nil {
			return err
		}
		out, err := a.Service.WriteProduct(r.Context(), t, cmd, r.PathValue(resource), raw, call)
		if err != nil {
			return err
		}
		if t.Channel == "service" {
			a.deletionLinks(t.Control, out)
			if location, _ := out["status_url"].(string); location != "" {
				w.Header().Set("Location", location)
			}
		}
		return respond(w, 202, out, nil)
	}
}

func (a API) deletionBatch(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	out, err := a.Service.ReadProduct(r.Context(), t, "getDeletionBatch", r.PathValue("batch_id"), domain.ProductCall{}, "BulkDeletionAcceptedResponse")
	if err != nil {
		return err
	}
	a.deletionLinks(t.Control, out)
	return respond(w, 200, out, nil)
}

// Status links exposed to dataset keys stay on the Service API, addressed
// by the Dify control id even when the engine has a different space id.
func (a API) serviceSpaceURL(control string) string {
	base := strings.TrimRight(strings.TrimSpace(a.Service.Auth.Config.ServiceAPIURL), "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	return base + "/knowledge-fs/spaces/" + url.PathEscape(control)
}

func (a API) deletionLinks(control string, out object) {
	base := a.serviceSpaceURL(control)
	setJob := func(item object) {
		if job, ok := item["job"].(object); ok {
			item["status_url"] = base + "/deletion-jobs/" + url.PathEscape(job["id"].(string))
		} else {
			item["status_url"] = nil
		}
	}
	if _, single := out["job"]; single {
		setJob(out)
		return
	}
	if batch, _ := out["batch_id"].(string); batch != "" {
		out["status_url"] = base + "/deletion-batches/" + url.PathEscape(batch)
	} else {
		out["status_url"] = nil
	}
	for _, key := range []string{"items", "results"} {
		rows, _ := out[key].([]any)
		for _, row := range rows {
			setJob(row.(object))
		}
	}
}
