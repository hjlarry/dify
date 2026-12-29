package transport

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
	"github.com/langgenius/dify/go-api/internal/trigger/usecase"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type API struct {
	Plugins          usecase.Plugins
	Webhooks         usecase.Webhooks
	TriggerURL       string
	WebhookBodyLimit int
}

func (a API) Register(mux *http.ServeMux) {
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"} {
		mux.HandleFunc(method+" /triggers/plugin/{endpoint}", a.plugin)
		mux.HandleFunc(method+" /triggers/webhook/{webhook}", a.webhook(false))
		mux.HandleFunc(method+" /triggers/webhook-debug/{webhook}", a.webhook(true))
	}
}

func (a API) webhook(debug bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("webhook")
		route, err := a.Webhooks.Store.Webhook(r.Context(), id, debug)
		if err != nil {
			a.webhookError(w, id, err)
			return
		}
		limit := int64(a.WebhookBodyLimit)
		if limit <= 0 {
			limit = 10 << 20
		}
		req, err := parseRequest(w, r, limit)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				size := "body"
				if r.ContentLength >= 0 {
					size = fmt.Sprintf("%d bytes", r.ContentLength)
				}
				htmlError(w, 413, fmt.Sprintf("Webhook request too large: %s exceeds maximum allowed size of %d bytes", size, limit))
				return
			}
			badRequest(w, err.Error())
			return
		}
		if err := a.Webhooks.Execute(r.Context(), route, req); err != nil {
			a.webhookError(w, id, err)
			return
		}
		if r.Method == "HEAD" || route.Config.Status == 204 || route.Config.Status == 304 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(route.Config.Status)
			return
		}
		httpserver.WriteJSON(w, route.Config.Status, route.Config.Reply())
	}
}

func htmlError(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!doctype html>\n<html lang=en>\n<title>%d %s</title>\n<h1>%s</h1>\n<p>%s</p>\n", status, http.StatusText(status), http.StatusText(status), html.EscapeString(detail))
}

func badRequest(w http.ResponseWriter, detail string) {
	httpserver.WriteJSON(w, 400, domain.Fields{"error": "Bad Request", "message": detail})
}

func (a API) webhookError(w http.ResponseWriter, id string, err error) {
	var invalid *usecase.InvalidInput
	switch {
	case errors.Is(err, domain.ErrUnavailable):
		htmlError(w, 404, "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
	case errors.As(err, &invalid):
		badRequest(w, invalid.Error())
	case errors.Is(err, domain.ErrRateLimited) || errors.Is(err, execution.ErrTriggerQuota):
		httpserver.WriteJSON(w, 429, domain.Fields{"error": "Too Many Requests", "message": "Trigger event quota exceeded. Please upgrade your plan."})
	case errors.Is(err, commercial.ErrQuotaExceeded):
		httpserver.WriteJSON(w, 429, domain.Fields{"error": "Too Many Requests", "message": "Workflow execution quota exceeded. Please upgrade your plan."})
	case errors.Is(err, domain.ErrNoListener):
		httpserver.WriteJSON(w, 409, domain.Fields{"error": "No active debug listener",
			"message":       "The webhook debug URL only works while the Variable Inspector is listening. Use the published webhook URL to execute the workflow in Celery.",
			"execution_url": strings.TrimRight(a.TriggerURL, "/") + "/triggers/webhook/" + url.PathEscape(id)})
	default:
		httpserver.WriteJSON(w, 500, domain.Fields{"error": "Internal server error", "message": "An internal error has occurred."})
	}
}
