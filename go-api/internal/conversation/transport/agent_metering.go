package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/metering"
)

func usageError(w http.ResponseWriter, err error) {
	var failure metering.Failure
	if !errors.As(err, &failure) {
		reject(w, err)
		return
	}
	status, msg := 400, failure.Error()
	switch failure {
	case metering.InvalidRequest:
		msg = "Invalid sandbox usage request."
	case metering.ImmutableStart:
		status = 409
	case "provider_project_mismatch", "sandbox_metering_project_not_allowed":
		status = 403
	case "sandbox_metering_disabled", "sandbox_metering_project_not_configured", "sandbox_metering_start_not_configured", "sandbox_metering_start_requires_whole_second":
		status = 503
	}
	httpserver.WriteError(w, status, failure.Error(), msg)
}

func (a API) usageState(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if len(q) != 1 {
		usageError(w, metering.InvalidRequest)
		return
	}
	s, err := a.Service.Workflows.SandboxUsage(r.Context(), q.Get("project_id"))
	if err != nil {
		usageError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, fields{"enabled": s.Enabled, "project_id": s.Project, "started_at": metering.ISO(s.Start),
		"checkpoint_at": metering.ISO(s.Checkpoint), "full_scan_at": metering.ISO(s.FullScan), "diagnostics": s.Diagnostics})
}

func (a API) usageEvents(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Project string           `json:"project_id"`
		Events  []metering.Event `json:"events"`
	}
	const limit = 1 << 20
	err := readAgentBody(w, r, &payload, limit)
	var large *http.MaxBytesError
	if r.ContentLength > limit || errors.As(err, &large) {
		httpserver.WriteError(w, 413, "request_entity_too_large", "The data value transmitted exceeds the capacity limit.")
		return
	}
	if err != nil {
		usageError(w, metering.InvalidRequest)
		return
	}
	result, err := a.Service.Workflows.SubmitSandboxUsage(r.Context(), payload.Project, payload.Events)
	if err != nil {
		usageError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, result)
}
