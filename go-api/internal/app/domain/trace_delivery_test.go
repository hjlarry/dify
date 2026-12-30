package domain

import (
	"errors"
	"testing"
	"time"
)

func TestTraceDelivery(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	c := TraceCollection{Owner: true, HasPayload: true, Pending: true, Terminal: now.Add(-time.Minute)}
	d := TraceDelivery{State: "collecting"}
	take := func(id string) bool { return d.Claim(c, id, now, time.Minute, 30*time.Second) }
	if take("early") {
		t.Fatal("collection timeout is exclusive")
	}
	now = now.Add(time.Second)
	blocked := d
	if !take("a") || d.Attempts != 1 || take("other") {
		t.Fatal("delegated timeout", d)
	}
	c.RequiredPending = true
	if blocked.Claim(c, "b", now, time.Minute, time.Minute) || blocked.Code != "agent_trace_collection_incomplete" || !errors.Is(blocked.Release(c, true), ErrTraceNoRetry) {
		t.Fatal("missing required batch", blocked)
	}
	c.RequiredPending = false
	now = now.Add(30 * time.Second)
	if take("b") || d.State != "exporting" {
		t.Fatal("premature takeover")
	}
	now = now.Add(time.Second)
	if take("b") || d.State != "uncertain" || d.Code != "export_lease_expired" {
		t.Fatal("lease expiry", d)
	}
	late := d
	ack := TraceExportResult{Outcome: TraceAcknowledged}
	if !late.Finish("a", ack, now, 8) || late.State != "accepted" || !errors.Is(late.Release(c, true), ErrTraceAccepted) {
		t.Fatal("late acknowledgement", late)
	}
	if !errors.Is(d.Release(c, false), ErrTraceDuplicate) || d.Release(c, true) != nil || d.Finish("a", ack, now, 8) || !take("b") {
		t.Fatal("manual retry", d)
	}
	if d.Finish("a", ack, now, 8) || !d.Finish("b", TraceExportResult{Outcome: TraceUncertain}, now, 8) || d.Code != "provider_acceptance_unknown" || take("c") {
		t.Fatal("stale token or uncertain retry", d)
	}
}

func TestTraceBackoff(t *testing.T) {
	now := time.Now()
	c := TraceCollection{Owner: true, HasPayload: true}
	d := TraceDelivery{State: "ready"}
	for _, seconds := range []int{5, 10, 20, 40, 80, 160, 300, 0} {
		if !d.Claim(c, "token", now, time.Minute, time.Minute) || !d.Finish("token", TraceExportResult{Outcome: TraceRetryable}, now, 8) {
			t.Fatal(d)
		}
		if seconds == 0 {
			break
		}
		if d.State != "retrying" || d.Next.Sub(now) != time.Duration(seconds)*time.Second || d.Claim(c, "early", now, time.Minute, time.Minute) {
			t.Fatal("backoff", seconds, d)
		}
		now = d.Next
	}
	if d.Code != "provider_retry_exhausted" || d.State != "failed" || d.Attempts != 8 || !d.Next.IsZero() {
		t.Fatal(d)
	}
	if d.Release(c, false) != nil {
		t.Fatal("safe retry rejected")
	}
	c.Owner = false
	if d.Claim(c, "missing", now, time.Minute, time.Minute) || d.Code != "tracing_owner_not_found" || !errors.Is(d.Release(c, true), ErrTraceNoRetry) {
		t.Fatal(d)
	}
}
