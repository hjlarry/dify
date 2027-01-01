package transport

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func parseCallQuery(q url.Values) (domain.CallLogQuery, string, string) {
	f := domain.CallLogQuery{Historical: true}
	view := "handoff"
	const invalid = "Invalid Agent Call log query."
	for name := range q {
		value := q.Get(name)
		switch name {
		case "view":
			switch value {
			case "handoff", "usage_summary", "internal_trace", "internal_trace_raw":
				view = value
			default:
				return f, view, invalid
			}
		case "call_id", "after_call_id":
			id, err := uuid.Parse(value)
			if err != nil {
				return f, view, invalid
			}
			if name == "call_id" {
				f.Call = id.String()
			} else {
				f.After = id.String()
			}
		case "historical":
			switch strings.ToLower(value) {
			case "true", "1", "y", "yes", "on", "t":
				f.Historical = true
			case "false", "0", "n", "no", "off", "f":
				f.Historical = false
			default:
				return f, view, invalid
			}
		case "step_key":
			f.StepKey = value
			if value == "" || utf8.RuneCountInString(value) > 2048 {
				return f, view, invalid
			}
		case "limit", "after_sequence", "offset", "revision":
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 {
				return f, view, invalid
			}
			switch name {
			case "limit":
				if n < 1 || n > 100 {
					return f, view, invalid
				}
				f.Limit = n
			case "after_sequence":
				if n > 2147483647 {
					return f, view, invalid
				}
				f.Sequence = int32(n)
			case "revision":
				f.Revision = &n
			case "offset":
				f.Offset = n
				if n > 100000 {
					return f, view, invalid
				}
			}
		default:
			return f, view, invalid
		}
	}
	if f.Limit == 0 {
		f.Limit = 50
		if f.Call != "" && view == "handoff" {
			f.Limit = 100
		}
	}
	if view == "usage_summary" && f.Call != "" {
		return f, view, "Use the Parent address for the usage summary."
	}
	if strings.HasPrefix(view, "internal_trace") && f.Call == "" {
		return f, view, "A Call is required for Internal trace."
	}
	if view == "internal_trace_raw" && f.StepKey == "" {
		return f, view, "A trace step is required for Raw Data."
	}
	return f, view, ""
}

func (a API) readCallLogs(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	o, err := callLogOrigin(r, p, mode)
	if err != nil {
		reject(w, err)
		return
	}
	f, view, invalid := parseCallQuery(r.URL.Query())
	if invalid != "" {
		httpserver.WriteError(w, 400, "invalid_param", invalid)
		return
	}
	ctx := r.Context()
	var result domain.CallInspection
	switch view {
	case "usage_summary":
		result, err = a.Service.CallUsage(ctx, o, func(agent string) (string, error) { return a.logTargetApp(ctx, p, agent) })
	default:
		result, err = a.Service.InspectCalls(ctx, o, f)
	}
	if err != nil {
		reject(w, err)
		return
	}
	if o.Run != "" {
		if _, err := a.Apps.Authorize(ctx, o.App, "app_create_and_management", false); err == nil {
			result.Workflow = &domain.CallWorkflowSource{App: o.App, Run: o.Run}
		}
	}
	if result.Detail != nil && result.Detail.TargetKind == "external" {
		if !a.readExternalCallTrace(w, r, p, f, view, &result) {
			return
		}
	} else if view == "internal_trace" || view == "internal_trace_raw" {
		reject(w, domain.ErrNoRun)
		return
	}
	if detail := result.Detail; detail != nil {
		if detail.TargetKind == "dify" {
			target, err := a.nativeLog(ctx, p, detail.Target, detail.ID)
			if err != nil {
				reject(w, err)
				return
			}
			detail.TargetExecution = target
		}
		a.displayFiles(ctx, o, detail)
	}
	if err = a.callLinks(ctx, o, &result); err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, result)
}
