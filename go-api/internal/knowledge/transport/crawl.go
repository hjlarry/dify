package transport

import (
	"errors"
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) websites(root *http.ServeMux) {
	a.handle(root, "POST", "/console/api/website/crawl", "", false, a.crawl)
	a.handle(root, "GET", "/console/api/website/crawl/status/{job}", "", false, a.crawl)
}
func (a API) crawl(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var result any
	var err error
	if r.Method == "POST" {
		var c domain.CrawlCommand
		if !httpserver.DecodeJSON(w, r, &c, maxBody) {
			return nil
		}
		result, err = a.Service.StartCrawl(r.Context(), s, c)
	} else {
		result, err = a.Service.CrawlProgress(r.Context(), s, r.URL.Query().Get("provider"), r.PathValue("job"))
	}
	if err != nil {
		var problem *identity.Rejection
		if errors.As(err, &problem) {
			return domain.CrawlError(problem.Message)
		}
		return domain.CrawlError("Crawl failed.")
	}
	return respond(w, 200, result, nil)
}
