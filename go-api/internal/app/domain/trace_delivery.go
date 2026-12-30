package domain

import (
	"strings"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrTraceRunMissing = identity.Reject(404, "tracing_run_not_found", "No collected trace is available to retry.")
	ErrTraceAccepted   = identity.Reject(409, "tracing_already_accepted", "An accepted trace cannot be exported again.")
	ErrTraceNoRetry    = identity.Reject(409, "tracing_retry_not_allowed", "This trace is not in a retryable state.")
	ErrTraceDuplicate  = identity.Reject(409, "tracing_duplicate_acknowledgement_required", "Acknowledge possible duplicates before retrying an uncertain export.")
)

type TraceRunRef struct{ Tenant, App, ID string }

type TraceDelivery struct {
	State, Code, Token       string
	Attempts                 int32
	Started, Heartbeat, Next time.Time
}

// Pending includes delegated calls. Only a missing non-delegated final batch
// prevents the parent from being exported after the collection timeout.
type TraceCollection struct {
	Owner, HasPayload, Pending, RequiredPending bool
	Terminal                                    time.Time
}

type ExportOutcome uint8

const (
	TraceRejected ExportOutcome = iota
	TraceAcknowledged
	TraceRetryable
	// An unconfirmed write must never be retried automatically.
	TraceUncertain
)

type TraceExportResult struct {
	Outcome                    ExportOutcome
	Code, ProviderID, TraceURL string
	SpanURLs                   map[string]string
}

func (d *TraceDelivery) Release(c TraceCollection, acknowledge bool) error {
	switch d.State {
	case "not_collected":
		return ErrTraceRunMissing
	case "accepted":
		return ErrTraceAccepted
	case "uncertain", "failed":
	default:
		return ErrTraceNoRetry
	}
	if !c.HasPayload || c.RequiredPending || strings.HasPrefix(d.Code, "tracing_") {
		return ErrTraceNoRetry
	}
	if d.State == "uncertain" && !acknowledge {
		return ErrTraceDuplicate
	}
	d.State, d.Code, d.Token, d.Next = "ready", "", "", time.Time{}
	return nil
}

func (d *TraceDelivery) Claim(c TraceCollection, token string, now time.Time, wait, lease time.Duration) bool {
	switch d.State {
	case "exporting":
		last := d.Heartbeat
		if last.IsZero() {
			last = d.Started
		}
		if !last.IsZero() && now.After(last.Add(lease)) {
			d.State, d.Code = "uncertain", "export_lease_expired"
		}
		return false
	case "ready", "retrying", "collecting":
	default:
		return false
	}
	if !c.HasPayload || c.Pending && (c.Terminal.IsZero() || !now.After(c.Terminal.Add(wait))) {
		return false
	}
	if c.RequiredPending {
		d.State, d.Code = "failed", "agent_trace_collection_incomplete"
		return false
	}
	if d.Next.After(now) {
		return false
	}
	if !c.Owner {
		d.State, d.Code = "failed", "tracing_owner_not_found"
		return false
	}
	d.State, d.Token = "exporting", token
	d.Started, d.Heartbeat = now, now
	d.Attempts++
	return true
}

// A late acknowledgement may settle an expired lease until a manual retry
// retires its token. Every other stale worker result is ignored.
func (d *TraceDelivery) Finish(token string, r TraceExportResult, now time.Time, maxAttempts int) bool {
	late := r.Outcome == TraceAcknowledged && d.State == "uncertain" && d.Code == "export_lease_expired"
	if token == "" || d.Token != token || d.State != "exporting" && !late {
		return false
	}
	d.Token, d.Next = "", time.Time{}
	switch {
	case r.Outcome == TraceAcknowledged:
		d.State, d.Code = "accepted", ""
	case r.Outcome == TraceUncertain:
		d.State, d.Code = "uncertain", "provider_acceptance_unknown"
	case r.Outcome == TraceRetryable && int(d.Attempts) >= maxAttempts:
		d.State, d.Code = "failed", "provider_retry_exhausted"
	case r.Outcome == TraceRetryable:
		d.State, d.Code = "retrying", "provider_temporarily_unavailable"
		seconds := min(300, 5<<min(6, max(0, d.Attempts-1)))
		d.Next = now.Add(time.Duration(seconds) * time.Second)
	default:
		d.State, d.Code = "failed", r.Code
		if d.Code == "" {
			d.Code = "provider_export_rejected"
		}
	}
	return true
}
