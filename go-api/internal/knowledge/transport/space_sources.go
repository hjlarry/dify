package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func (a API) registerSourceActions(mux *http.ServeMux) {
	const source = "/sources/{source_id}"
	const run = "/source-workflows/{run_id}"
	const workflow = "SourceWorkflowResponse"
	mux.HandleFunc("POST "+productSpace+source+"/async-import", a.consoleProduct(a.asyncSourceImport, true))
	mux.HandleFunc("POST "+productSpace+run+"/retry", a.consoleProduct(a.retrySourceImport, true))
	for _, route := range []struct{ path, operation, model, reply string }{
		{"/sources", "createSource", "SourceCreatePayload", "SourceResponse"},
		{"/source-connections", "createSourceConnection", "SourceConnectionCreatePayload", "SourceConnectionResponse"},
	} {
		cmd := usecase.ProductWrite{Operation: route.operation, Input: route.model, Reply: route.reply}
		mux.HandleFunc("POST "+productSpace+route.path, a.consoleProduct(a.productWrite("", 201, cmd), true))
		cmd.Input = "Service" + route.model
		mux.HandleFunc("POST "+serviceSpace+route.path, a.serviceProduct(a.productWrite("", 201, cmd)))
	}
	mux.HandleFunc("PATCH "+productSpace+source, a.consoleProduct(a.editSource, true))
	mux.HandleFunc("PATCH "+serviceSpace+source, a.serviceProduct(a.productWrite("source_id", 200, usecase.ProductWrite{Operation: "updateSource", Input: "ServiceSourceUpdatePayload", Reply: "SourceResponse"})))
	for _, route := range []struct {
		method, path, operation, resource, input, reply string
		status                                          int
	}{
		{"POST", "/source-connections/{connection_id}/refresh", "refreshSourceConnection", "", "SourceConnectionRefreshPayload", "SourceConnectionResponse", 200},
		{"POST", source + "/test", "testSource", "source_id", "", "SourceCredentialTestResponse", 200},
		{"POST", source + "/sync", "syncSource", "source_id", "", workflow, 202},
		{"POST", source + "/crawl-preview", "previewSourceCrawl", "source_id", "", workflow, 202},
		{"POST", source + "/crawl-import", "importSelectedSourceCrawl", "source_id", "CrawlImportPayload", workflow, 202},
		{"POST", source + "/workflow-imports", "importSourceWorkflow", "source_id", "SourceWorkflowImportPayload", workflow, 202},
		{"PUT", source + "/sync-policy", "updateSourceSyncPolicy", "source_id", "SourceSyncPolicyPayload", "SourceSyncPolicyResponse", 200},
		{"POST", run + "/cancel", "cancelSourceWorkflow", "run_id", "SourceWorkflowCancelPayload", workflow, 200},
		{"POST", run + "/selection", "selectCrawlPreviewPages", "run_id", "CrawlPreviewSelectionPayload", workflow, 202},
	} {
		cmd := usecase.ProductWrite{Operation: route.operation, Input: route.input, Reply: route.reply, Idempotent: route.status == 202}
		action := a.productWrite(route.resource, route.status, cmd)
		mux.HandleFunc(route.method+" "+productSpace+route.path, a.consoleProduct(action, true))
		mux.HandleFunc(route.method+" "+serviceSpace+route.path, a.serviceProduct(action))
	}
	mux.HandleFunc("POST "+serviceSpace+source+"/crawl", a.serviceProduct(a.productWrite("source_id", 202, usecase.ProductWrite{Operation: "previewSourceCrawl", Reply: workflow, Idempotent: true})))
	mux.HandleFunc("POST "+serviceSpace+run+"/retry", a.serviceProduct(a.productWrite("run_id", 200, usecase.ProductWrite{Operation: "retrySourceWorkflow", Reply: workflow})))

	for _, route := range []struct{ suffix, operation, model string }{
		{"/import", "importSourcePages", "SourceImportPagesPayload"},
		{"/import-files", "importSourceFiles", "SourceImportFilesPayload"},
	} {
		console := usecase.ProductWrite{Operation: route.operation, Input: route.model, Reply: "SourceImportResponse"}
		service := usecase.ProductWrite{Operation: "importSourceWorkflow", Input: route.model, Reply: workflow, Idempotent: true}
		mux.HandleFunc("POST "+productSpace+source+route.suffix, a.consoleProduct(a.productWrite("source_id", 200, console), true))
		mux.HandleFunc("POST "+serviceSpace+source+route.suffix, a.serviceProduct(a.productWrite("source_id", 202, service)))
	}
}

func (a API) asyncSourceImport(w http.ResponseWriter, r *http.Request, target usecase.ProductTarget) error {
	body, err := productBody(w, r)
	if err != nil {
		return err
	}
	key := r.Header.Get("Idempotency-Key")
	if domain.ProductIdempotency(key) != nil {
		return domain.ErrProductRequest
	}
	row, err := a.Service.ImportSource(r.Context(), target, r.PathValue("source_id"), key, body)
	return respond(w, 202, row, err)
}

func (a API) retrySourceImport(w http.ResponseWriter, r *http.Request, target usecase.ProductTarget) error {
	row, err := a.Service.RetrySourceImport(r.Context(), target, r.PathValue("run_id"))
	return respond(w, 200, row, err)
}

func (a API) editSource(w http.ResponseWriter, r *http.Request, target usecase.ProductTarget) error {
	raw, err := productBody(w, r)
	if err != nil {
		return err
	}
	row, err := a.Service.EditSource(r.Context(), target, r.PathValue("source_id"), raw)
	return respond(w, 200, row, err)
}
