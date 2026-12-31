package archive

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// A V1 run has a single ZIP and one archive log per app log, or a
// single archive log if the run never produced an app log.
type LegacyRun struct {
	Tenant, App, Flow, ID string
	Created               time.Time
	Logs                  []string
}

func (r LegacyRun) Month() WorkspaceMonth {
	t := r.Created.UTC()
	return WorkspaceMonth{Tenant: r.Tenant, Period: Period{Year: t.Year(), Month: int(t.Month())}}
}

func (r LegacyRun) Valid() bool {
	for _, v := range []string{r.Tenant, r.App, r.Flow, r.ID} {
		id, err := uuid.Parse(v)
		if err != nil || id.String() != v {
			return false
		}
	}
	return !r.Created.IsZero() && r.Month().Valid()
}

func (r LegacyRun) Check(s Snapshot) error {
	if !r.Valid() {
		return ErrScope
	}
	if err := s.Validate(r.Month(), []string{r.ID}); err != nil {
		return err
	}
	root := s["workflow_runs"][0]
	if root.String("app_id") != r.App || root.String("workflow_id") != r.Flow || !root["created_at"].(time.Time).Equal(r.Created) {
		return ErrScope
	}
	return s.CheckInactive()
}

// Only these nullable columns were introduced after the V1 writer.
// Never discard an unrecognized value or synthesize a missing identity.
func DecodeLegacyRecord(table string, line []byte) (Record, error) {
	var added []string
	switch table {
	case "workflow_runs":
		added = []string{"task_id", "stop_requested_at", "agent_calls_closed_at", "connection_context"}
	case "workflow_node_executions":
		added = []string{"triggered_from_workflow_id", "triggered_from_node_execution_id", "agent_workspace_binding_id"}
	}
	if len(added) == 0 {
		return DecodeRecord(table, string(line))
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(line, &fields) != nil || fields == nil {
		return nil, ErrRecord
	}
	for _, col := range added {
		if _, ok := fields[col]; !ok {
			fields[col] = json.RawMessage("null")
		}
	}
	return decodeFields(table, fields)
}

// V1 restore can complete a partially present history. Every existing
// value must be identical and belong to this ZIP.
func (s Snapshot) Missing(live Snapshot) (Snapshot, error) {
	if err := s.CheckLive(live, false); err != nil {
		return nil, err
	}
	missing := Snapshot{}
	for name, rows := range s {
		seen := map[string]bool{}
		for _, r := range live[name] {
			seen[r.String("id")] = true
		}
		for _, r := range rows {
			if !seen[r.String("id")] {
				missing[name] = append(missing[name], r)
			}
		}
	}
	return missing, nil
}
