package transport

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"net/http"
)

func (a API) registerSpaceOverview(mux *http.ServeMux) {
	for _, route := range []struct{ path, operation, query, reply string }{
		{"stats", "getOverviewStats", "OverviewWindowQuery", "OverviewStatsResponse"},
		{"query-outcomes", "getOverviewQueryOutcomes", "OverviewWindowQuery", "OverviewQueryOutcomesResponse"},
		{"inventory", "getOverviewInventory", "", "OverviewInventoryResponse"},
		{"attention", "listOverviewAttention", "OverviewAttentionListQuery", "OverviewAttentionListResponse"},
		{"activity", "listOverviewActivity", "OverviewActivityListQuery", "OverviewActivityListResponse"},
		{"health", "getOverviewHealth", "", "OverviewHealthResponse"},
	} {
		mux.HandleFunc("GET "+productSpace+"/overview/"+route.path, a.consoleProduct(func(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
			params, err := usecase.OverviewQuery(route.query, queryObject(r))
			if err != nil {
				return err
			}
			var out domain.Object
			if route.path == "stats" {
				out, err = a.Service.OverviewStats(r.Context(), t, params)
			} else {
				out, err = a.Service.ReadProduct(r.Context(), t, route.operation, "", domain.ProductCall{Query: params}, route.reply)
			}
			return respond(w, 200, out, err)
		}, false))
	}
}
