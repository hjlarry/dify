package metering

import (
	"maps"
	"reflect"
	"time"
)

type Counts struct {
	Accepted   int `json:"accepted"`
	Duplicates int `json:"duplicates"`
	Conflicts  int `json:"conflicts"`
	Ignored    int `json:"ignored"`
}

type Entry struct {
	ID, Source, EventID, Type       string
	SandboxID, ExecutionID, Purpose string
	Occurred, Processed             time.Time
	Payload, Resolution             map[string]any
	Hash, Status, Reason            string
	Versions                        []map[string]any
}

type Decision struct {
	Duplicate, Project bool
}

func (e *Entry) Canonical() map[string]any {
	m, _ := e.Resolution["canonical"].(map[string]any)
	return m
}

func (e *Entry) remember(d Delivery, now time.Time) {
	for _, v := range e.Versions {
		if v["hash"] == d.Hash {
			return
		}
	}
	e.Versions = append(e.Versions, map[string]any{"hash": d.Hash, "payload": d.Payload, "received_at": ISO(now)})
}

// Exclude an incomplete execution once its first reliable start proves it
// predates metering. Keep the original delivery and every distinct correction.
func (e *Entry) Exclude(d Delivery, now time.Time) {
	e.remember(d, now)
	if e.Resolution == nil {
		e.Resolution = map[string]any{}
	}
	e.Resolution["scope"] = "excluded_before_activation"
}

// Enrichment fills holes but never replaces observed resource quantities.
// Ownership hints are the exception; they are checked against the database.
func enrich(old, next map[string]any) (map[string]any, bool) {
	merged := maps.Clone(old)
	for k, v := range next {
		if v == nil {
			continue
		}
		prev := old[k]
		a, left := prev.(map[string]any)
		b, right := v.(map[string]any)
		if left && right {
			sub, ok := enrich(a, b)
			if !ok {
				return nil, false
			}
			v = sub
		} else if prev != nil && !reflect.DeepEqual(prev, v) {
			return nil, false
		}
		merged[k] = v
	}
	return merged, true
}

func (e *Entry) merge(d Delivery) map[string]any {
	prev := e.Canonical()
	if len(prev) == 0 || d.Source != "provider" || e.Status == "conflict" {
		return nil
	}
	incoming := maps.Clone(d.Canonical)
	delete(incoming, "metadata")
	merged, ok := enrich(prev, incoming)
	if !ok {
		return nil
	}
	if meta, _ := d.Canonical["metadata"].(map[string]any); len(meta) > 0 {
		merged["metadata"] = meta
	}
	return merged
}

// Reconcile preserves the original envelope. Identical provider retries may
// resolve a formerly unknown owner. A less complete replay must not undo a
// prior enrichment, and an event conflict remains sticky.
func (e *Entry) Reconcile(d Delivery, now time.Time) (Decision, error) {
	if e.Hash == d.Hash {
		return Decision{Duplicate: true, Project: d.Source == "provider" && e.Status != "conflict"}, nil
	}
	canonical, digest := d.Canonical, d.Hash
	if e.Hash != "" {
		e.remember(d, now)
		canonical = e.merge(d)
		if canonical == nil {
			e.Status, e.Reason = "conflict", "event_content_conflict"
			return Decision{}, nil
		}
		if reflect.DeepEqual(canonical, e.Canonical()) {
			return Decision{Duplicate: true}, nil
		}
		var err error
		if digest, err = Digest(canonical); err != nil {
			return Decision{}, err
		}
	} else {
		e.Source, e.EventID, e.Type, e.Payload = d.Source, d.ID, d.Type, d.Payload
		e.Occurred = d.Occurred
		e.Versions = []map[string]any{}
		if d.Sandbox != nil {
			e.SandboxID = *d.Sandbox
		}
		if d.Execution != nil {
			e.ExecutionID = *d.Execution
		}
	}
	e.Resolution = map[string]any{"canonical": canonical}
	e.Hash, e.Processed = digest, now
	if e.Source == "provider" {
		e.SandboxID, _ = canonical["sandbox_id"].(string)
		e.ExecutionID, _ = canonical["execution_id"].(string)
		return Decision{Project: true}, nil
	}
	if e.Type == "collector_checkpoint" {
		e.Purpose, _ = e.Payload["mode"].(string)
		e.Status = "applied"
	} else {
		e.Status, e.Reason = "unresolved", "provider_retention_gap"
	}
	return Decision{}, nil
}

type State struct {
	Enabled                     bool
	Project                     string
	Start, Checkpoint, FullScan time.Time
	Diagnostics                 Diagnostics
}

type Diagnostics struct {
	Unresolved   int64 `json:"unresolved_events"`
	Conflicts    int64 `json:"conflict_events"`
	Open         int64 `json:"open_executions"`
	Unattributed int64 `json:"unattributed_executions"`
}
