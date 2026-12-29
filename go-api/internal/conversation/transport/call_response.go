package transport

import (
	"errors"
	"time"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func callFailure(err error) fields {
	var rejection run.CallError
	reason := "operation_rejected"
	if errors.As(err, &rejection) {
		reason = string(rejection)
	} else if errors.Is(err, run.ErrCallUnavailable) {
		reason = "call_unavailable"
	}
	return fields{"kind": "error", "reason": reason}
}

func callValue(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Python's datetime.isoformat emits UTC offsets, and six fractional
// places only when there are nonzero microseconds.
func callDetails(c run.CallRecord) fields {
	facts := fields{}
	for name, v := range map[string]time.Time{"deadline_at": c.Deadline, "wait_ended_at": c.WaitEnded, "stop_requested_at": c.StopRequested, "cancel_dispatched_at": c.CancelDispatched, "stop_confirmed_at": c.StopConfirmed} {
		if v.IsZero() {
			continue
		}
		layout := "2006-01-02T15:04:05"
		if v.Nanosecond()/1000 != 0 {
			layout += ".000000"
		}
		facts[name] = v.UTC().Format(layout + "-07:00")
	}
	for k, v := range map[string]string{"wait_ended_reason": c.WaitReason, "stop_requested_reason": c.StopReason, "stop_confirmed_source": c.StopSource, "last_execution_state": c.LastState} {
		if v != "" {
			facts[k] = v
		}
	}
	return facts
}

func queryResponse(c run.CallRecord, page run.CallPage) fields {
	if page.Items == nil {
		page.Items = []run.CallMessage{}
	}
	out := fields{"kind": "call", "call_id": c.ID, "context_id": callValue(c.Context), "status": c.Status, "input": c.Input, "output": c.Output, "reason": callValue(c.Reason),
		"stop_requested": !c.StopRequested.IsZero(), "consumed": c.Consumed, "events": page.Items, "can_supplement": c.CanSupplement, "next_sequence": page.Cursor, "has_more": page.More}
	if len(c.Files) > 0 {
		out["files"] = c.Files
	}
	if facts := callDetails(c); len(facts) > 0 {
		out["status_details"] = facts
	}
	return out
}

func updateResponse(u run.CallUpdate) fields {
	out := fields{"kind": u.Kind, "call_id": u.ID}
	switch u.Kind {
	case "terminal":
		result := fields{"key": u.Key, "status": u.Status, "output_data": u.Payload, "reason": callValue(u.Reason)}
		if len(u.Files) > 0 {
			result["files"] = u.Files
		}
		if len(u.Partial) > 0 {
			result["partial_events"] = u.Partial
		}
		out["result"], out["delivery_token"] = result, u.Token
	case "actionable":
		out["sequence"], out["payload"] = u.Sequence, u.Payload
	case "pending":
		out["sequence"] = u.Sequence
	case "ended":
		if u.Partial == nil {
			u.Partial = []run.CallMessage{}
		}
		out["status"], out["reason"], out["partial_events"] = callValue(u.Status), callValue(u.Reason), u.Partial
	}
	return out
}

func inboxResponse(v run.CallInbox) fields {
	if v.State != "ready" {
		return fields{"kind": v.State}
	}
	items := make([]fields, len(v.Results))
	for i, item := range v.Results {
		items[i] = updateResponse(item)
	}
	out := fields{"results": items}
	if v.Active {
		out["has_calls"] = true
	}
	if v.NextQuestion != "" {
		out["next_question_id"] = v.NextQuestion
	}
	if v.NextCall != "" {
		out["next_call_id"] = v.NextCall
	}
	return out
}
