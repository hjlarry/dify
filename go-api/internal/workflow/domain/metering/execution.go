package metering

import (
	"strings"
	"time"
)

type Owner struct{ Tenant, App, Agent, Binding, Workspace string }

type Execution struct {
	ID, SandboxID, ExecutionID string
	Owner
	Attribution, State, Quality, Source     string
	Template, Build                         *string
	CPU, Memory, Duration                   *int64
	Started, Terminal, Reconciled           time.Time
	StartSource, CloseReason, TerminalEvent string
	Precision, Revision                     int32
}

func (x *Execution) MarkConflict() {
	if x.ID != "" {
		x.Quality = "conflict"
		x.Revision++
	}
}

func (x *Execution) attribute(owner Owner, another bool) {
	if owner.Binding == "" || x.Attribution == "conflict" {
		return
	}
	if x.Binding != "" {
		if x.Owner != owner {
			x.Attribution = "conflict"
		}
		return
	}
	if another {
		x.Attribution = "conflict"
		return
	}
	x.Owner, x.Attribution = owner, "resolved"
}

func retain[T comparable](dst **T, v T) bool {
	if *dst != nil {
		return **dst == v
	}
	*dst = &v
	return true
}

// Project folds one accepted provider event into its physical execution.
// The first terminal event owns the close time. Earlier lifecycle notices
// delivered late cannot reopen it or add a second duration.
func (x *Execution) Project(e *Entry, newID string, start, now time.Time, excluded bool, owner Owner, another bool) error {
	data := e.Canonical()
	if data["version"] != "v2" || e.SandboxID == "" || e.ExecutionID == "" {
		e.Status, e.Reason = "unresolved", "incomplete_provider_execution"
		return nil
	}
	at, err := Timestamp(data["started_at"])
	if err != nil {
		return err
	}
	conflict := func(reason string) error {
		e.Status, e.Reason = "conflict", reason
		x.MarkConflict()
		return nil
	}
	if !at.IsZero() && at.Before(start) {
		return conflict("execution_start_scope_conflict")
	}
	if excluded {
		if !at.IsZero() {
			return conflict("execution_start_scope_conflict")
		}
		e.Status, e.Reason = "applied", "execution_predates_activation"
		return nil
	}
	if x.ID == "" {
		*x = Execution{ID: newID, SandboxID: e.SandboxID, ExecutionID: e.ExecutionID, Attribution: "unresolved", State: "open", Quality: "pending", Source: "unknown", Revision: 1}
	}
	if x.SandboxID != e.SandboxID || !at.IsZero() && !x.Started.IsZero() && !x.Started.Equal(at) {
		return conflict("execution_identity_conflict")
	}
	if !at.IsZero() && x.Started.IsZero() {
		x.Started, x.StartSource, x.Precision = at, "provider_execution", 1000
	}
	x.attribute(owner, another)
	for _, v := range []struct {
		key string
		dst **string
	}{{"template_id", &x.Template}, {"template_build_id", &x.Build}} {
		if data[v.key] != nil {
			value, ok := data[v.key].(string)
			if !ok {
				return Failure("invalid_provider_identifier")
			}
			if !retain(v.dst, value) {
				return conflict("execution_resources_conflict")
			}
		}
	}
	for _, v := range []struct {
		key string
		dst **int64
	}{{"vcpu_count", &x.CPU}, {"memory_mib", &x.Memory}} {
		if data[v.key] != nil {
			n, ok := integer(data[v.key], 1)
			if !ok {
				return Failure("invalid_provider_quantity")
			}
			if !retain(v.dst, n) {
				return conflict("execution_resources_conflict")
			}
		}
	}
	terminal := e.Type == "sandbox.lifecycle.paused" || e.Type == "sandbox.lifecycle.killed"
	if terminal {
		if data["duration_ms"] != nil {
			n, ok := integer(data["duration_ms"], 0)
			if !ok {
				return Failure("invalid_provider_quantity")
			}
			if !retain(&x.Duration, n) {
				return conflict("execution_duration_conflict")
			}
		}
		x.State = "closed"
		if x.Quality != "conflict" && x.Duration != nil && !x.Started.IsZero() && x.CPU != nil && x.Memory != nil {
			x.Quality, x.Source = "metered", "provider_execution"
		}
		if x.TerminalEvent == "" {
			x.TerminalEvent, x.Terminal, x.CloseReason = e.ID, e.Occurred, strings.TrimPrefix(e.Type, "sandbox.lifecycle.")
		}
	}
	x.Reconciled = now
	x.Revision++
	switch {
	case x.Quality == "conflict":
		e.Status, e.Reason = "conflict", "execution_conflict"
	case x.Quality == "metered" || e.Type == "sandbox.lifecycle.created" || e.Type == "sandbox.lifecycle.resumed" || e.Type == "sandbox.lifecycle.updated":
		e.Status, e.Reason = "applied", ""
	default:
		e.Status, e.Reason = "unresolved", "incomplete_provider_execution"
	}
	return nil
}
