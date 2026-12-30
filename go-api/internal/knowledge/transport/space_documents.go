package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"net/http"
)

func (a API) registerSpaceDocuments(mux *http.ServeMux) {
	a.registerDocumentChanges(mux)
	const media = productSpace + "/documents/{document_id}/multimodal"
	mux.HandleFunc("GET "+media, a.consoleProduct(a.spaceManifest, false))
	mux.HandleFunc("GET "+media+"/{item...}", a.consoleProduct(a.spaceMedia, false))
	mux.HandleFunc("GET "+productSpace+"/logical-documents/{document_id}/download", a.consoleProduct(a.spaceDocumentDownload, true))
	mux.HandleFunc("POST "+productSpace+"/logical-documents/download-zip", a.consoleProduct(a.spaceDocumentArchive, true))
	for _, route := range []struct{ path, operation, resource, query, reply string }{
		{"/documents", "listDocuments", "", "CursorQuery", "DocumentListResponse"},
		{"/documents/{document_id}", "getDocument", "document_id", "", "DocumentResponse"},
		{"/documents/{document_id}/outline", "getDocumentOutline", "document_id", "", "DocumentOutlineResponse"},
		{"/documents/{document_id}/revisions", "listDocumentRevisions", "document_id", "CursorQuery", "DocumentRevisionListResponse"},
		{"/documents/{document_id}/revisions/{revision}/chunks", "listDocumentChunks", "document_id", "DocumentChunkListQuery", "DocumentChunkListResponse"},
		{"/documents/{document_id}/revisions/{revision}/chunks/{chunk_id}", "getDocumentChunk", "document_id", "", "DocumentChunkResponse"},
		{"/logical-documents/{document_id}", "getLogicalDocument", "document_id", "", "LogicalDocumentResponse"},
		{"/document-references/resolve", "resolveDocumentReference", "", "DocumentReferenceQuery", "ResolvedDocumentReferenceResponse"},
		{"/bulk-jobs/{job_id}", "getBulkJob", "job_id", "", "BulkJobResponse"},
		{"/jobs/{job_id}", "getCompilationJob", "job_id", "", "DocumentCompilationJobResponse"},
	} {
		read := a.productRead(route.operation, route.resource, route.query, route.reply)
		mux.HandleFunc("GET "+productSpace+route.path, a.consoleProduct(read, false))
		mux.HandleFunc("GET "+serviceSpace+route.path, a.serviceProduct(read))
	}
	mux.HandleFunc("GET "+productSpace+"/logical-documents", a.consoleProduct(a.productRead("listLogicalDocuments", "", "LogicalDocumentListQuery", "LogicalDocumentListResponse"), false))
	mux.HandleFunc("GET "+serviceSpace+"/logical-documents", a.serviceProduct(a.productRead("listLogicalDocuments", "", "CursorQuery", "LogicalDocumentListResponse")))
	const tasks = serviceSpace + "/logical-documents/{document_id}/processing-tasks"
	mux.HandleFunc("GET "+tasks, a.serviceProduct(a.productRead("listDocumentProcessingTasks", "document_id", "CursorQuery", "DocumentProcessingTaskListResponse")))
	mux.HandleFunc("GET "+tasks+"/{task_id}", a.serviceProduct(a.productRead("getDocumentProcessingTask", "task_id", "", "DocumentProcessingTaskResponse")))
}
func (a API) registerDocumentChanges(mux *http.ServeMux) {
	for _, job := range []struct{ method, path, op string }{
		{"DELETE", "/jobs/{job_id}", "cancelCompilationJob"},
		{"POST", "/jobs/{job_id}/retry", "retryCompilationJob"},
	} {
		action := a.productWrite("job_id", 200, usecase.ProductWrite{Operation: job.op, Reply: "DocumentCompilationJobResponse"})
		mux.HandleFunc(job.method+" "+productSpace+job.path, a.consoleProduct(action, true))
		mux.HandleFunc(job.method+" "+serviceSpace+job.path, a.serviceProduct(action))
	}
	const fields = productSpace + "/metadata"
	mux.HandleFunc("GET "+fields, a.consoleProduct(a.productRead("listMetadataFields", "", "MetadataFieldListQuery", "MetadataFieldListResponse"), false))
	for _, route := range []struct {
		method, path, resource, op, body, reply string
		status                                  int
	}{
		{"POST", "/metadata", "", "createMetadataField", "MetadataFieldCreatePayload", "MetadataFieldResponse", 201},
		{"PATCH", "/metadata/{field_id}", "", "updateMetadataField", "MetadataFieldUpdatePayload", "MetadataFieldResponse", 200},
		{"DELETE", "/metadata/{field_id}", "", "deleteMetadataField", "", "MetadataFieldDeleteResponse", 200},
		{"PATCH", "/logical-documents/{document_id}", "document_id", "updateLogicalDocumentAvailability", "DocumentAvailabilityPayload", "LogicalDocumentResponse", 200},
		{"PATCH", "/logical-documents", "", "bulkUpdateLogicalDocumentAvailability", "BulkDocumentAvailabilityPayload", "BulkDocumentAvailabilityResponse", 200},
	} {
		cmd := usecase.ProductWrite{Operation: route.op, Input: route.body, Reply: route.reply}
		mux.HandleFunc(route.method+" "+productSpace+route.path, a.consoleProduct(a.productWrite(route.resource, route.status, cmd), true))
	}
	edit := a.productWrite("document_id", 200, usecase.ProductWrite{Operation: "updateDocumentMetadata", Input: "DocumentMetadataPayload", Reply: "LogicalDocumentResponse"})
	mux.HandleFunc("PATCH "+productSpace+"/documents/{document_id}", a.consoleProduct(edit, true))
	mux.HandleFunc("PATCH "+serviceSpace+"/documents/{document_id}", a.serviceProduct(edit))
	reindex := usecase.ProductWrite{Operation: "reindexDocuments", Input: "DocumentReindexPayload", Reply: "DocumentReindexResponse"}
	mux.HandleFunc("POST "+productSpace+"/documents/reindex", a.consoleProduct(a.productWrite("", 200, reindex), true))
	mux.HandleFunc("POST "+serviceSpace+"/documents/reindex", a.serviceProduct(a.productWrite("", 202, reindex)))
}
