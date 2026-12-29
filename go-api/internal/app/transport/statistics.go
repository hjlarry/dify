package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) statistics(mux *http.ServeMux) {
	for _, group := range []struct {
		prefix  string
		metrics []string
	}{
		{"", []string{"daily-messages", "daily-conversations", "daily-end-users", "token-costs", "average-session-interactions", "user-satisfaction-rate", "average-response-time", "tokens-per-second"}},
		{"workflow/", []string{"daily-conversations", "daily-terminals", "token-costs", "average-app-interactions"}},
	} {
		for _, name := range group.metrics {
			a.handle(mux, "GET", "/apps/{app}/"+group.prefix+"statistics/"+name, "app_monitor", false, func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
				q := r.URL.Query()
				data, err := a.Service.Statistics(r.Context(), sc, group.prefix+name, q.Get("start"), q.Get("end"))
				if err != nil {
					return err
				}
				httpserver.WriteJSON(w, 200, domain.View{"data": data})
				return nil
			})
		}
	}
}
