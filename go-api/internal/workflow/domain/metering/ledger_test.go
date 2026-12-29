package metering

import (
	"encoding/json"
	"testing"
	"time"
)

func normalized(t *testing.T, id, eventType string, change func(map[string]any)) Delivery {
	t.Helper()
	e := eventFixture(t)
	e.ID, e.Type = id, eventType
	e.Payload["id"], e.Payload["type"] = id, eventType
	if change != nil {
		change(e.Payload["eventData"].(map[string]any)["execution"].(map[string]any))
	}
	d, err := e.Normalize("proj", time.Time{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestUsageReplay(t *testing.T) {
	now, _ := Timestamp("2026-06-02T01:00:00Z")
	var x Execution
	e := Entry{ID: "one"}
	owner := Owner{Tenant: "tenant", Binding: "one"}
	apply := func(d Delivery, expect Decision) {
		t.Helper()
		decision, err := e.Reconcile(d, now)
		if err != nil || decision != expect {
			t.Fatal(decision, err)
		}
		if decision.Project {
			if err = x.Project(&e, "physical", time.Time{}, now, false, owner, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	missing := normalized(t, "evt", "sandbox.lifecycle.killed", func(m map[string]any) { delete(m, "executionTime") })
	full := normalized(t, "evt", "sandbox.lifecycle.killed", nil)
	apply(missing, Decision{Project: true})
	if e.Status != "unresolved" || x.State != "closed" || x.Quality != "pending" || x.Duration != nil {
		t.Fatal(e, x)
	}
	apply(full, Decision{Project: true})
	if e.Status != "applied" || e.Hash != full.Hash || x.Quality != "metered" || *x.Duration != 0 || x.Attribution != "resolved" || x.Owner != owner || len(e.Versions) != 1 {
		t.Fatal(e, x)
	}
	if _, ok := e.Payload["eventData"].(map[string]any)["execution"].(map[string]any)["executionTime"]; ok {
		t.Fatal("overwrote original payload")
	}
	apply(missing, Decision{Duplicate: true})
	apply(missing, Decision{Duplicate: true})
	if len(e.Versions) != 2 {
		t.Fatal(e.Versions)
	}
	owner.Binding = "two"
	apply(full, Decision{Duplicate: true, Project: true})
	if x.Attribution != "conflict" || x.Binding != "one" || x.Quality != "metered" {
		t.Fatal(x)
	}
	diff := normalized(t, "evt", "sandbox.lifecycle.killed", func(m map[string]any) { m["executionTime"] = json.Number("1") })
	apply(diff, Decision{})
	apply(diff, Decision{})
	if e.Status != "conflict" || e.Reason != "event_content_conflict" || len(e.Versions) != 3 {
		t.Fatal(e)
	}
	apply(full, Decision{Duplicate: true})
}

func TestExecutionOrder(t *testing.T) {
	now, _ := Timestamp("2026-06-02T01:00:00Z")
	var x Execution
	apply := func(id, kind string, change func(map[string]any)) Entry {
		t.Helper()
		d := normalized(t, id, "sandbox.lifecycle."+kind, change)
		e := Entry{ID: id}
		if _, err := e.Reconcile(d, now); err != nil {
			t.Fatal(err)
		}
		if err := x.Project(&e, "exec", time.Time{}, now, false, Owner{Binding: "other"}, true); err != nil {
			t.Fatal(err)
		}
		return e
	}
	apply("terminal", "paused", nil)
	apply("late", "created", nil)
	apply("killed", "killed", nil)
	if x.Quality != "metered" || x.State != "closed" || x.TerminalEvent != "terminal" || x.CloseReason != "paused" || x.Revision != 4 || x.Attribution != "conflict" || x.Binding != "" {
		t.Fatal(x)
	}
	e := apply("duration", "killed", func(m map[string]any) { m["executionTime"] = json.Number("10") })
	if e.Reason != "execution_duration_conflict" || x.Quality != "conflict" || *x.Duration != 0 {
		t.Fatal(e, x)
	}
	e = apply("resource", "updated", func(m map[string]any) { m["memoryMb"] = json.Number("4096") })
	if e.Reason != "execution_resources_conflict" || *x.Memory != 512 {
		t.Fatal(e, x)
	}
	e = apply("identity", "updated", func(m map[string]any) { m["startedAt"] = "2026-06-01T23:00:00Z" })
	if e.Reason != "execution_identity_conflict" {
		t.Fatal(e)
	}
	if e = apply("replay", "paused", nil); e.Reason != "execution_conflict" || x.Quality != "conflict" {
		t.Fatal(e, x)
	}
}

func TestExecutionActivation(t *testing.T) {
	start, _ := Timestamp("2026-06-03T00:00:00Z")
	for _, test := range []struct {
		missing bool
		want    string
	}{{true, "execution_predates_activation"}, {false, "execution_start_scope_conflict"}} {
		d := normalized(t, "e", "sandbox.lifecycle.created", func(p map[string]any) {
			if test.missing {
				delete(p, "startedAt")
			}
		})
		e := Entry{ID: "id"}
		var x Execution
		if _, err := e.Reconcile(d, start); err != nil {
			t.Fatal(err)
		}
		if err := x.Project(&e, "physical", start, start, true, Owner{}, false); err != nil || e.Reason != test.want || x.ID != "" {
			t.Fatal(err, e, x)
		}
	}
}
