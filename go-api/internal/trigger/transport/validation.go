package transport

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
)

func (a API) validateDraft(w http.ResponseWriter, r *http.Request, draft provider.TriggerValidation, raw []byte) {
	wire, err := a.Plugins.ValidateDraft(r.Context(), draft, raw)
	var res *http.Response
	var body []byte
	if err == nil {
		res, body, err = parseReply(wire)
	}
	if err != nil {
		body = []byte("An internal error has occurred.")
		res = &http.Response{StatusCode: 500, Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}}}
	}
	_, data, _ := bytes.Cut(raw, []byte("\r\n\r\n"))
	requestHeaders := logHeaders(r.Header)
	requestHeaders["Host"] = r.Host
	if r.ContentLength > 0 {
		requestHeaders["Content-Length"] = strconv.FormatInt(r.ContentLength, 10)
	}
	log := provider.TriggerLog{ID: uuid.NewString(), Endpoint: draft.Endpoint, Created: time.Now().UTC().Format("2006-01-02T15:04:05.000000"),
		Request:  provider.Object{"method": r.Method, "url": httpserver.RequestOrigin(r) + r.URL.RequestURI(), "headers": requestHeaders, "data": logData(data)},
		Response: provider.Object{"status_code": res.StatusCode, "headers": logHeaders(res.Header), "data": logData(body)}}
	if err := a.Plugins.Drafts.AppendTriggerLog(r.Context(), log); err != nil {
		pluginError(w, domain.ErrSubscription)
		return
	}
	writePluginReply(w, r, res, body)
}

func logHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for key, values := range h {
		out[key] = strings.Join(values, ",")
	}
	return out
}

// Bound Redis diagnostics independently of the signed bytes sent to the plugin.
func logData(data []byte) string {
	const limit = 1 << 20
	if len(data) > limit {
		return string(data[:limit]) + "…"
	}
	return string(data)
}
