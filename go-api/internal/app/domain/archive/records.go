package archive

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var ErrRecord = errors.New("incompatible workflow archive record")

// TableNames is also the insertion order. Remove children in reverse order.
func TableNames() []string {
	return []string{"workflow_runs", "workflow_app_logs", "workflow_node_executions", "workflow_node_execution_offload", "workflow_pauses", "workflow_pause_reasons", "workflow_trigger_logs"}
}

// Columns follows the 1.21.1 SQLAlchemy mapper. In particular, inherited
// columns appear at the end rather than in PostgreSQL physical order.
func Columns(table string) []string {
	switch table {
	case "workflow_runs":
		return strings.Fields("tenant_id app_id workflow_id type triggered_from version task_id stop_requested_at agent_calls_closed_at connection_context status created_by_role created_by id graph inputs outputs error elapsed_time total_tokens total_steps created_at finished_at exceptions_count")
	case "workflow_app_logs":
		return strings.Fields("id tenant_id app_id workflow_id workflow_run_id created_from created_by_role created_by created_at")
	case "workflow_node_executions":
		return strings.Fields("tenant_id app_id workflow_id triggered_from index node_id node_type title status created_by_role created_by id workflow_run_id predecessor_node_id node_execution_id agent_workspace_binding_id inputs process_data outputs error elapsed_time execution_metadata created_at finished_at triggered_from_workflow_id triggered_from_node_execution_id")
	case "workflow_node_execution_offload":
		return strings.Fields("id tenant_id app_id node_execution_id type file_id created_at")
	case "workflow_pauses":
		return strings.Fields("workflow_id workflow_run_id state_object_key resumed_at id created_at updated_at")
	case "workflow_pause_reasons":
		return strings.Fields("pause_id type_ form_id message node_id id created_at updated_at")
	case "workflow_trigger_logs":
		return strings.Fields("id tenant_id app_id workflow_id workflow_run_id root_node_id trigger_metadata trigger_type trigger_data inputs outputs status error queue_name celery_task_id created_by_role created_by retry_count elapsed_time total_tokens created_at triggered_at finished_at")
	}
	return nil
}

type ColumnKind int

const (
	Text ColumnKind = iota
	Integer
	Decimal
	Timestamp
)

func Kind(name string) ColumnKind {
	switch name {
	case "index", "total_tokens", "total_steps", "exceptions_count", "retry_count":
		return Integer
	case "elapsed_time":
		return Decimal
	}
	if strings.HasSuffix(name, "_at") {
		return Timestamp
	}
	return Text
}

// All seven tables are flat. Even serialized graphs and metadata are
// opaque strings. Never decode and re-encode user content in an archive.
type Record map[string]any
type Snapshot map[string][]Record

// DecodeRecord reads PostgreSQL row_to_json. Refuse schema drift before
// archiving because a column dropped here cannot be restored later.
func DecodeRecord(table, raw string) (Record, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) != nil {
		return nil, ErrRecord
	}
	return decodeFields(table, fields)
}

func decodeFields(table string, fields map[string]json.RawMessage) (Record, error) {
	columns := Columns(table)
	if len(columns) == 0 || len(columns) != len(fields) {
		return nil, ErrRecord
	}
	row := make(Record, len(fields))
	for _, col := range columns {
		v, ok := fields[col]
		if !ok {
			return nil, ErrRecord
		}
		if string(v) == "null" {
			row[col] = nil
			continue
		}
		switch Kind(col) {
		case Integer:
			var n int64
			if json.Unmarshal(v, &n) != nil {
				return nil, ErrRecord
			}
			row[col] = n
		case Decimal:
			var n float64
			if json.Unmarshal(v, &n) != nil {
				return nil, ErrRecord
			}
			row[col] = n
		case Timestamp:
			var text string
			if json.Unmarshal(v, &text) != nil {
				return nil, ErrRecord
			}
			t, err := time.Parse("2006-01-02T15:04:05", text)
			if err != nil || t.Nanosecond()%1000 != 0 {
				return nil, ErrRecord
			}
			row[col] = t
		default:
			var text string
			if json.Unmarshal(v, &text) != nil {
				return nil, ErrRecord
			}
			row[col] = text
		}
	}
	return row, nil
}
