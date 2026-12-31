package transport

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) registerStreams(mux *http.ServeMux) {
	// Dify 1.21.1 retired the buffered query endpoint.
	mux.HandleFunc("POST "+productSpace+"/queries", a.consoleProduct(func(http.ResponseWriter, *http.Request, usecase.ProductTarget) error {
		return domain.ErrProductOperation
	}, false))
	mux.HandleFunc("POST "+productSpace+"/queries/admission", a.consoleProduct(a.admitQuery, true))
	mux.HandleFunc("POST "+serviceSpace+"/queries/admission", a.serviceProduct(a.admitQuery))
	mux.HandleFunc("POST "+productSpace+"/query-stream-capability", a.consoleProduct(a.streamCapability, true))
	mux.HandleFunc("POST "+spaceRoot+"/tasks/{task_id}/stream-capability", a.consoleProduct(a.streamCapability, true))
	mux.HandleFunc("POST "+spaceRoot+"/query-stream", a.proxyStream(false))
	mux.HandleFunc("POST /v1/knowledge-fs/query-stream", a.proxyStream(true))
	mux.HandleFunc("GET "+spaceRoot+"/research-tasks/{task_id}/events", a.proxyStream(false))
}

func (a API) streamAdmissionURL(g domain.SpaceGrant) string {
	base, prefix := a.Service.Auth.Config.ConsoleAPIURL, "/console/api"
	if g.Channel == "service" {
		base, prefix = a.Service.Auth.Config.ServiceAPIURL, "/v1"
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if !strings.HasSuffix(base, prefix) {
		base += prefix
	}
	if g.Operation == "streamResearchTask" {
		return base + "/knowledge-fs/research-tasks/" + url.PathEscape(g.Resource) + "/events?knowledgeSpaceId=" + url.QueryEscape(g.Space)
	}
	return base + "/knowledge-fs/query-stream"
}

func (a API) admitQuery(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	data, err := productBody(w, r)
	if err != nil {
		return err
	}
	return a.sendAdmission(w, r, t, "", data)
}

func (a API) streamCapability(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget) error {
	task := r.PathValue("task_id")
	if task != "" {
		data, err := productBody(w, r)
		if err != nil {
			return err
		}
		if t.Control, err = usecase.StreamControl(data); err != nil {
			return err
		}
	}
	return a.sendAdmission(w, r, t, task, nil)
}

func (a API) sendAdmission(w http.ResponseWriter, r *http.Request, t usecase.ProductTarget, task string, query object) error {
	g, request, err := a.Service.AdmitStream(r.Context(), t, task, query)
	if err != nil {
		return err
	}
	out := object{"token": g.Token, "operation_id": g.Operation, "expires_at": g.ExpiresAt.UTC().Format(time.RFC3339), "url": a.streamAdmissionURL(g)}
	if request != nil {
		out["request"], out["trace_id"] = request, g.Trace
	}
	return respond(w, 200, out, nil)
}

func streamHeaders(r *http.Request, service bool) (domain.ProductStream, error) {
	var input domain.ProductStream
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(r.Header.Values("Authorization")) != 1 || len(token) == 0 || len(token) > 16<<10 || strings.IndexFunc(token, unicode.IsSpace) >= 0 {
		if service {
			return input, domain.ErrProductCredential
		}
		return input, domain.ErrProductAccess
	}
	trace := strings.TrimSpace(r.Header.Get("X-Trace-Id"))
	if trace == "" || len(trace) > 255 || len(r.Header.Values("X-Trace-Id")) != 1 || strings.ContainsAny(trace, "\x00\r\n") {
		if service {
			return input, domain.ErrProductRequest
		}
		return input, domain.ErrProductRejected
	}
	return domain.ProductStream{Task: r.PathValue("task_id"), Token: token, Trace: trace}, nil
}

func (a API) proxyStream(service bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.Service.Spaces == nil {
			httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
			return
		}
		input, err := streamHeaders(r, service)
		var raw object
		if err == nil {
			if input.Task == "" {
				raw, err = productBody(w, r)
			} else {
				raw = queryObject(r)
			}
		}
		var stream domain.SpaceEvents
		if err == nil {
			stream, err = a.Service.OpenProductStream(r.Context(), input, raw)
		}
		if err != nil {
			if service {
				writeServiceProductError(w, err)
			} else {
				writeProductError(w, err)
			}
			return
		}
		defer func() { _ = stream.Body.Close() }()
		if stream.Status >= 200 && stream.Status < 300 {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("X-Accel-Buffering", "no")
		}
		for key, val := range stream.Headers {
			w.Header().Set(key, val)
		}
		w.WriteHeader(stream.Status)
		controller := http.NewResponseController(w)
		if controller.Flush() != nil {
			return
		}
		buf := make([]byte, 32<<10)
		for {
			n, err := stream.Body.Read(buf)
			if n > 0 {
				if _, e := w.Write(buf[:n]); e != nil || controller.Flush() != nil {
					return
				}
			}
			if err != nil {
				if err != io.EOF && r.Context().Err() == nil {
					panic(http.ErrAbortHandler)
				}
				return
			}
		}
	}
}
