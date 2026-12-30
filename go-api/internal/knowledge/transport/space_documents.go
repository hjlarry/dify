package transport

import "net/http"

func (a API) registerSpaceDocuments(mux *http.ServeMux) {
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
