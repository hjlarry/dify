package domain

import (
	"context"
	"time"
)

type ExternalObservationStore interface {
	ExternalCallTrace(context.Context, Scope, string, string) (ExternalTraceRecord, View, error)
	ClaimExternalTrace(context.Context, bool) (*ExternalTraceDelivery, error)
	ExternalTraceLive(context.Context, *ExternalTraceDelivery) bool
	FinishExternalTrace(context.Context, *ExternalTraceDelivery, TraceExportResult) error
	ExternalTraceOwner(context.Context, string, string) (ExternalOwnerRef, error)
	ExternalTraceSnapshot(context.Context, ExternalOwnerRef) (ExternalTraceRecord, error)
	ExternalRawStep(context.Context, ExternalOwnerRef, string) (View, error)
	ExternalTraceDeliveries(context.Context, ExternalOwnerRef) ([]View, error)
	ExternalTraceCapture(context.Context, ExternalOwnerRef) (View, error)
	RetryExternalDelivery(context.Context, ExternalOwnerRef, string, bool) error
}

type ExternalOwnerRef struct {
	ID, Tenant, Actor, Agent, App, Origin string
}

type ExternalTraceRecord struct {
	State       string
	Revision    int
	Frozen      bool
	Bytes       int
	Diagnostics []string
	Rows        []ExternalTraceRow
}

func (v ExternalTraceRecord) Page(id string, offset, limit int, rev *int) (View, error) {
	if rev != nil && v.Revision != *rev {
		return nil, ErrExternalConflict
	}
	steps := []ExternalStep{}
	var next *int
	if offset < len(v.Rows) {
		end := min(offset+limit, len(v.Rows))
		for _, r := range v.Rows[offset:end] {
			steps = append(steps, r.ExternalStep)
		}
		if end < len(v.Rows) {
			next = &end
		}
	}
	return View{"invocation_id": id, "state": v.State, "revision": v.Revision, "received_steps": len(v.Rows), "steps": steps, "next_offset": next, "diagnostics": v.Diagnostics}, nil
}

type ExternalTraceDelivery struct {
	ID, Tenant, Invocation, Lease, Provider, Encrypted string
	Tree                                               TraceTree
	Until                                              time.Time
}

func (d *ExternalTraceDelivery) Valid() bool { return d.Tree.valid() }
