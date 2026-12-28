package transport

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (a API) serviceLogs(w http.ResponseWriter, r *http.Request) {
	_, p := serviceSubject(r)
	a.logs(w, r, p, false)
}

func (a API) consoleLogs(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if workflowMode(w, mode, false) {
		a.logs(w, r, p, true)
	}
}

func pageNumber(q url.Values, name string, fallback, maximum int) (int, bool) {
	if !q.Has(name) {
		return fallback, true
	}
	v, err := strconv.Atoi(q.Get(name))
	return v, err == nil && v >= 1 && v <= maximum
}
func logTime(text string) (time.Time, bool) {
	if text == "" {
		return time.Time{}, true
	}
	for _, format := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(format, text); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}
func logFilter(q url.Values, console bool) (domain.LogFilter, bool) {
	f := domain.LogFilter{Keyword: q.Get("keyword"), Account: q.Get("created_by_account"), Session: q.Get("created_by_end_user_session_id"), Status: q.Get("status")}
	switch f.Status {
	case "", "succeeded", "failed", "stopped":
	case "running", "scheduled", "paused", "partial-succeeded", "pending":
		if !console {
			return f, false
		}
	default:
		return f, false
	}
	var ok bool
	if f.Page, ok = pageNumber(q, "page", 1, 99999); !ok {
		return f, false
	}
	if f.Limit, ok = pageNumber(q, "limit", 20, 100); !ok {
		return f, false
	}
	if f.Before, ok = logTime(q.Get("created_at__before")); !ok {
		return f, false
	}
	if f.After, ok = logTime(q.Get("created_at__after")); !ok {
		return f, false
	}
	if !console {
		return f, true
	}
	switch strings.ToLower(q.Get("detail")) {
	case "1", "true", "yes", "on":
		f.Detail = true
	case "0", "false", "no", "off", "":
	default:
		return f, false
	}
	for field, dest := range map[string]*[]string{"end_user_ids": &f.EndUsers, "account_ids": &f.Accounts} {
		if len(q[field]) > 100 {
			return f, false
		}
		for _, v := range q[field] {
			id, err := uuid.Parse(v)
			if err != nil {
				return f, false
			}
			*dest = append(*dest, id.String())
		}
	}
	return f, true
}

func (a API) logs(w http.ResponseWriter, r *http.Request, p domain.Principal, console bool) {
	f, ok := logFilter(r.URL.Query(), console)
	if !ok {
		httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid workflow log filter.")
		return
	}
	f.Tenant, f.App = p.Tenant, p.App
	page, err := a.Service.Runs.Logs(r.Context(), f)
	if errors.Is(err, domain.ErrLogAccount) {
		httpserver.WriteError(w, 400, "invalid_param", "Account not found: "+f.Account)
		return
	}
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, page)
}
