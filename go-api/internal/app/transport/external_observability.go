package transport

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) externalObservability(mux *http.ServeMux) {
	const inv = "/external-agent-invocations/{invocation}"
	a.handle(mux, "GET", inv+"/trace", "", false, a.externalTrace)
	a.handle(mux, "GET", inv+"/trace/steps/{step}", "", false, a.externalTrace)
	a.handle(mux, "GET", "/apps/{app}"+inv+"/trace-capture", "", false, a.externalCapture)
	a.handle(mux, "GET", inv+"/trace-deliveries", "", false, a.externalDeliveries)
	a.handle(mux, "POST", inv+"/trace-deliveries/{delivery}/retry", "", false, a.externalDeliveries)
	const config = "/external-agents/{agent}/tracing-config"
	a.handle(mux, "GET", config, "", false, a.externalTraceConfig)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		a.handle(mux, method, config+"/{provider}", "", false, a.externalTraceConfig)
	}
	a.handle(mux, "GET", "/external-agents/{agent}/monitoring", "", false, a.externalMonitoring)
}

func (a API) externalMonitoring(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	q := r.URL.Query()
	for k := range q {
		switch k {
		case "start", "end", "app_id", "timezone":
		default:
			return domain.ErrExternalInput
		}
	}
	from, err := domain.ExternalDate(q.Get("start"))
	if err != nil {
		return err
	}
	to, err := domain.ExternalDate(q.Get("end"))
	if err != nil {
		return err
	}
	if q.Has("app_id") && uuid.Validate(q.Get("app_id")) != nil {
		return domain.ErrForbidden
	}
	if q.Has("timezone") && q.Get("timezone") == "" {
		return domain.ErrExternalInput
	}
	result, err := a.Service.ExternalMonitoring(r.Context(), sc, domain.ExternalWindow{Start: from, End: to, Zone: q.Get("timezone")}, q.Get("app_id"))
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func (a API) externalTraceConfig(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	ctx, name := r.Context(), r.PathValue("provider")
	if err := a.Service.ExternalTraceAdmin(ctx, sc, name); err != nil {
		return err
	}
	var result domain.View
	var err error
	switch r.Method {
	case http.MethodGet:
		result, err = a.Service.ExternalTraceSettings(ctx, sc, name)
	case http.MethodPut:
		var in domain.ExternalTraceForm
		if err = externalPayload(w, r, &in); err != nil {
			return err
		}
		result, err = a.Service.SaveExternalTraceSettings(ctx, sc, name, in)
	case http.MethodDelete:
		q := r.URL.Query()
		rev, e := strconv.Atoi(q.Get("expected_revision"))
		if e != nil || rev < 1 || len(q) != 1 {
			return domain.ErrExternalInput
		}
		if err = a.Service.Apps.SaveExternalTraceConfig(ctx, sc, domain.ExternalTraceConfig{Provider: name, Revision: rev}, true); err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	}
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func (a API) externalTrace(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	owner, err := a.Service.ExternalObservation(ctx, sc, r.PathValue("invocation"))
	if err != nil {
		return err
	}
	if step := r.PathValue("step"); step != "" {
		result, err := a.Service.Apps.ExternalRawStep(ctx, owner, step)
		if err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, result)
		return nil
	}
	offset, limit := 0, 50
	var rev *int
	for key, values := range r.URL.Query() {
		value, e := strconv.Atoi(values[0])
		if e != nil || value < 0 {
			return domain.ErrExternalInput
		}
		switch key {
		case "limit":
			limit = value
		case "offset":
			offset = value
		case "revision":
			rev = &value
		default:
			return domain.ErrExternalInput
		}
	}
	if offset > 100000 || limit < 1 || limit > 100 {
		return domain.ErrExternalInput
	}
	record, err := a.Service.Apps.ExternalTraceSnapshot(ctx, owner)
	if err != nil {
		return err
	}
	result, err := record.Page(owner.ID, offset, limit, rev)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func (a API) externalCapture(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	owner, err := a.Service.ExternalObservation(r.Context(), sc, r.PathValue("invocation"))
	if err != nil {
		return err
	}
	result, err := a.Service.Apps.ExternalTraceCapture(r.Context(), owner)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func (a API) externalDeliveries(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	owner, err := a.Service.ExternalObservation(ctx, sc, r.PathValue("invocation"))
	if err != nil {
		return err
	}
	if r.Method == http.MethodPost {
		sc.Agent = owner.Agent
		if err = a.Service.ExternalTraceAdmin(ctx, sc, ""); err != nil {
			return err
		}
		var form struct {
			Ack bool `json:"acknowledge_possible_duplicates"`
		}
		if r.ContentLength != 0 {
			if err = externalPayload(w, r, &form); err != nil {
				return err
			}
		}
		if err = a.Service.Apps.RetryExternalDelivery(ctx, owner, r.PathValue("delivery"), form.Ack); err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	}
	deliveries, err := a.Service.Apps.ExternalTraceDeliveries(ctx, owner)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"data": deliveries})
	return nil
}
