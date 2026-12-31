package archive

import (
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
)

var ErrDrift = errors.New("live workflow history differs from archive")

func (r Record) String(name string) string {
	s, _ := r[name].(string)
	return s
}

// A bundle is a closed set of history rows. A nested workflow tool's
// nodes can belong to another app, but never another tenant.
func (s Snapshot) Validate(m WorkspaceMonth, ids []string) error {
	if !m.Valid() || uuid.Validate(m.Tenant) != nil || len(ids) == 0 || len(s) != len(TableNames()) || len(s["workflow_runs"]) != len(ids) {
		return ErrScope
	}
	index := make(map[string]map[string]Record, len(s))
	for _, table := range TableNames() {
		rows, ok := s[table]
		if !ok {
			return ErrRecord
		}
		byID := make(map[string]Record, len(rows))
		index[table] = byID
		for _, row := range rows {
			id := row.String("id")
			if key, err := uuid.Parse(id); err != nil || key.String() != id || byID[id] != nil {
				return ErrRecord
			}
			byID[id] = row
			if table != "workflow_pauses" && table != "workflow_pause_reasons" && row.String("tenant_id") != m.Tenant {
				return ErrScope
			}
			switch table {
			case "workflow_runs":
				t, ok := row["created_at"].(time.Time)
				if !ok || t.UTC().Year() != m.Year || int(t.UTC().Month()) != m.Month || row.String("type") != "workflow" ||
					!slices.Contains([]string{"succeeded", "failed", "partial-succeeded", "stopped"}, row.String("status")) {
					return ErrScope
				}
				if uuid.Validate(row.String("app_id")) != nil || uuid.Validate(row.String("workflow_id")) != nil {
					return ErrScope
				}
			case "workflow_node_execution_offload":
				node := index["workflow_node_executions"][row.String("node_execution_id")]
				if node == nil || node.String("app_id") != row.String("app_id") {
					return ErrScope
				}
			case "workflow_pause_reasons":
				if index["workflow_pauses"][row.String("pause_id")] == nil {
					return ErrScope
				}
			default:
				run := index["workflow_runs"][row.String("workflow_run_id")]
				if run == nil {
					return ErrScope
				}
				if table == "workflow_pauses" {
					if row.String("workflow_id") != run.String("workflow_id") {
						return ErrScope
					}
				} else if table != "workflow_node_executions" && row.String("app_id") != run.String("app_id") {
					return ErrScope
				}
			}
		}
	}
	runs := index["workflow_runs"]
	for _, id := range ids {
		if runs[id] == nil {
			return ErrScope
		}
		delete(runs, id)
	}
	return nil
}

// Compare every live value, including nullable columns. Deletion can
// reconcile a partially removed bundle. Restoration requires either a
// completely empty scope or an exact match, never a merge.
func (s Snapshot) CheckLive(live Snapshot, exact bool) error {
	if len(live) != len(s) {
		return ErrDrift
	}
	for table, archived := range s {
		rows, ok := live[table]
		if !ok || len(rows) > len(archived) || exact && len(rows) != len(archived) {
			return ErrDrift
		}
		byID := make(map[string]Record, len(archived))
		for _, r := range archived {
			byID[r.String("id")] = r
		}
		for _, r := range rows {
			id := r.String("id")
			if byID[id] == nil || !maps.Equal(r, byID[id]) {
				return ErrDrift
			}
			delete(byID, id)
		}
	}
	return nil
}
