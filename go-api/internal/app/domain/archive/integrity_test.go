package archive

import (
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestArchiveRelationships(t *testing.T) {
	tenant, app, child, workflow := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	m := WorkspaceMonth{tenant, Period{2025, 4}}
	id := uuid.NewString()
	run := Record{"id": id, "tenant_id": tenant, "app_id": app, "workflow_id": workflow, "type": "workflow", "status": "stopped", "created_at": time.Date(2025, 4, 30, 23, 59, 0, 0, time.UTC)}
	log := Record{"id": uuid.NewString(), "tenant_id": tenant, "app_id": app, "workflow_run_id": id}
	node := Record{"id": uuid.NewString(), "tenant_id": tenant, "app_id": child, "workflow_run_id": id}
	file := Record{"id": uuid.NewString(), "tenant_id": tenant, "app_id": child, "node_execution_id": node["id"]}
	pause := Record{"id": uuid.NewString(), "workflow_id": workflow, "workflow_run_id": id}
	reason := Record{"id": uuid.NewString(), "pause_id": pause["id"]}
	trigger := maps.Clone(log)
	trigger["id"] = uuid.NewString()
	s := Snapshot{"workflow_runs": {run}, "workflow_app_logs": {log}, "workflow_node_executions": {node}, "workflow_node_execution_offload": {file}, "workflow_pauses": {pause}, "workflow_pause_reasons": {reason}, "workflow_trigger_logs": {trigger}}
	if err := s.Validate(m, []string{id}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		row   Record
		field string
		value any
	}{
		{run, "status", "running"}, {run, "created_at", time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC)}, {log, "app_id", child}, {node, "tenant_id", uuid.NewString()},
		{file, "node_execution_id", id}, {pause, "workflow_id", id}, {reason, "pause_id", id}, {trigger, "workflow_run_id", app},
	} {
		old := bad.row[bad.field]
		bad.row[bad.field] = bad.value
		if err := s.Validate(m, []string{id}); !errors.Is(err, ErrScope) {
			t.Fatal(bad.field, err)
		}
		bad.row[bad.field] = old
	}
	if s.Validate(m, []string{app}) == nil {
		t.Fatal("accepted another run")
	}
	s["workflow_app_logs"] = append(s["workflow_app_logs"], log)
	if !errors.Is(s.Validate(m, []string{id}), ErrRecord) {
		t.Fatal("accepted duplicate log")
	}
}

func TestArchiveSubset(t *testing.T) {
	a, b := Record{"id": "a", "data": "x"}, Record{"id": "b", "data": nil}
	s := Snapshot{"workflow_runs": {a, b}}
	for _, tc := range []struct {
		rows          []Record
		subset, exact bool
	}{
		{[]Record{b, a}, true, true}, {nil, true, false}, {[]Record{b}, true, false},
		{[]Record{a, a}, false, false}, {[]Record{{"id": "a", "data": "y"}}, false, false},
		{[]Record{{"id": "b", "data": ""}}, false, false}, {[]Record{{"id": "c"}}, false, false},
	} {
		live := Snapshot{"workflow_runs": tc.rows}
		if (s.CheckLive(live, false) == nil) != tc.subset || (s.CheckLive(live, true) == nil) != tc.exact {
			t.Fatal(tc)
		}
	}
}
