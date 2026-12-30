package transport

import "net/http"

func (a API) registerQuality(mux *http.ServeMux) {
	for _, r := range []struct{ path, operation, resource, query, reply string }{
		{"/traces", "listTraces", "", "TraceListQuery", "TraceListResponse"},
		{"/traces/{trace_id}", "getTrace", "trace_id", "", "AnswerTraceResponse"},
		{"/traces/{trace_id}/evidence", "listTraceEvidence", "trace_id", "TraceEntriesQuery", "TraceEntryListResponse"},
		{"/traces/{trace_id}/conflicts", "listTraceConflicts", "trace_id", "TraceEntriesQuery", "TraceEntryListResponse"},
		{"/traces/{trace_id}/missing", "listTraceMissing", "trace_id", "TraceEntriesQuery", "TraceEntryListResponse"},
	} {
		read := a.productRead(r.operation, r.resource, r.query, r.reply)
		mux.HandleFunc("GET "+productSpace+r.path, a.consoleProduct(read, false))
		mux.HandleFunc("GET "+serviceSpace+r.path, a.serviceProduct(read))
	}
}
