package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"net/http"
)

func (a API) registerTidy(mux *http.ServeMux) {
	const root = productSpace + "/tidy"
	for _, route := range []struct{ path, op, query, reply string }{
		{"/settings", "getTidySettings", "", "TidySettingsResponse"},
		{"/summary", "getTidySummary", "", "TidySummaryResponse"},
		{"/findings", "listTidyFindings", "TidyFindingQuery", "TidyFindingListResponse"},
		{"/scans", "listTidyScans", "TidyScanQuery", "TidyScanListResponse"},
	} {
		mux.HandleFunc("GET "+root+route.path, a.consoleProduct(a.productRead(route.op, "", route.query, route.reply), false))
	}
	for _, route := range []struct{ method, path, op, input, reply string }{
		{"PATCH", "/settings", "updateTidySettings", "TidySettingsPayload", "TidySettingsResponse"},
		{"POST", "/findings/{finding_id}/actions", "actOnTidyFinding", "TidyActionPayload", "TidyFindingResponse"},
		{"POST", "/retry", "retryTidyScans", "", "TidyRetryResponse"},
	} {
		cmd := usecase.ProductWrite{Operation: route.op, Input: route.input, Reply: route.reply}
		mux.HandleFunc(route.method+" "+root+route.path, a.consoleProduct(a.productWrite("", 200, cmd), false))
	}
}
