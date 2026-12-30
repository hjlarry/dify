package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"net/http"
)

func (a API) registerQuality(mux *http.ServeMux) {
	const base = productSpace + "/quality"
	const golden = productSpace + "/golden-questions"
	const bad = base + "/bad-cases"
	const replay = base + "/replay-runs"
	for _, r := range []struct{ path, op, query, reply string }{
		{golden, "listGoldenQuestions", "CursorQuery", "GoldenQuestionListResponse"},
		{bad, "listQualityBadCases", "CursorQuery", "BadCaseListResponse"},
		{bad + "/{bad_case_id}", "getQualityBadCase", "", "BadCaseResponse"},
		{bad + "/{bad_case_id}/trace-reference", "getQualityBadCaseTraceReference", "", "BadCaseTraceReferenceResponse"},
		{replay, "listQualityReplays", "QualityReplayListQuery", "QualityReplayListResponse"},
		{replay + "/{run_id}", "getQualityReplay", "QualityReplayDetailQuery", "QualityReplayResponse"},
	} {
		mux.HandleFunc("GET "+r.path, a.consoleProduct(a.productRead(r.op, "", r.query, r.reply), false))
	}
	for _, r := range []struct {
		method, path, op, input, reply string
		status                         int
	}{
		{"POST", golden, "createGoldenQuestion", "GoldenQuestionPayload", "GoldenQuestionResponse", 201},
		{"POST", golden + "/evidence-matches", "matchGoldenQuestionEvidence", "GoldenQuestionEvidenceMatchPayload", "GoldenQuestionEvidenceMatchResponse", 200},
		{"POST", golden + "/bulk-import", "bulkImportGoldenQuestions", "GoldenQuestionBulkImportPayload", "GoldenQuestionBulkImportResponse", 201},
		{"PATCH", golden + "/{question_id}", "updateGoldenQuestion", "GoldenQuestionPayload", "GoldenQuestionResponse", 200},
		{"DELETE", golden + "/{question_id}", "deleteGoldenQuestion", "", "", 204},
		{"POST", bad, "createQualityBadCase", "BadCaseCreatePayload", "BadCaseResponse", 201},
		{"PATCH", bad + "/{bad_case_id}", "updateQualityBadCase", "BadCaseUpdatePayload", "BadCaseResponse", 200},
		{"POST", replay, "createQualityReplay", "QualityReplayPayload", "QualityReplayResponse", 202},
	} {
		cmd := usecase.ProductWrite{Operation: r.op, Input: r.input, Reply: r.reply, Idempotent: r.op == "createQualityReplay"}
		mux.HandleFunc(r.method+" "+r.path, a.consoleProduct(a.productWrite("", r.status, cmd), true))
	}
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
