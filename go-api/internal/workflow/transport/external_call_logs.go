package transport

import (
	"errors"
	"net/http"

	apps "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// An authorized handoff may remain visible without access to the target's
// trace. A direct trace read, including Raw Data, must fail closed.
func (a API) readExternalCallTrace(w http.ResponseWriter, r *http.Request, p domain.Principal, f domain.CallLogQuery, view string, result *domain.CallInspection) bool {
	d := result.Detail
	sc := apps.Scope{Tenant: p.Tenant, Account: p.User, Agent: d.Target}
	key := ""
	if view == "internal_trace_raw" {
		key = f.StepKey
	}
	record, raw, err := a.Apps.ExternalCallTrace(r.Context(), sc, d.ID, key)
	if view == "handoff" {
		status := &domain.CallTraceStatus{}
		var reason string
		switch {
		case errors.Is(err, apps.ErrForbidden):
			status.State, reason = "permission_denied", "trace_permission_denied"
		case errors.Is(err, apps.ErrExternalGone):
			status.State, reason = "unavailable", "trace_expired"
		case errors.Is(err, apps.ErrAgentMissing):
			status.State, reason = "unavailable", "trace_invocation_unavailable"
		case err != nil:
			reject(w, err)
			return false
		case record.State == "received" && len(record.Rows) > 0:
			status.State = "available"
		case record.State == "unavailable":
			status.State, reason = "unavailable", "trace_unavailable"
		default:
			status.State, reason = "not_collected", "trace_"+record.State
		}
		if reason != "" {
			status.Reason = &reason
		}
		if err != nil {
			d.TraceOwner = nil
		}
		d.InternalTrace = status
		return true
	}
	if err == nil && view == "internal_trace" {
		result.Trace, err = record.Page(d.ID, f.Offset, f.Limit, f.Revision)
	}
	switch {
	case err == nil:
		result.Raw = raw
		result.Detail = nil
		return true
	case errors.Is(err, apps.ErrAgentMissing):
		reject(w, domain.ErrNoRun)
	case errors.Is(err, apps.ErrForbidden):
		httpserver.WriteError(w, 403, "forbidden", "permission_denied")
	case errors.Is(err, apps.ErrExternalGone):
		httpserver.WriteError(w, 410, "gone", "trace_expired")
	case errors.Is(err, apps.ErrExternalConflict):
		httpserver.WriteError(w, 409, "conflict", "trace_revision_changed")
	default:
		reject(w, err)
	}
	return false
}
