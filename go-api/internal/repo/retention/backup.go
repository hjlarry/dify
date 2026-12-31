package retention

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

var errLogSnapshot = errors.New("invalid free-plan log snapshot")

// Match the 1.21.1 to_dict projections. Do not expose internal runtime
// fields (including connection_context) through a generic model dump.
var logBackupFields = map[string][]string{
	"messages":          strings.Fields("id app_id conversation_id model_provider model_id inputs query total_price message answer status error message_metadata from_source from_end_user_id from_account_id created_at updated_at agent_based workflow_run_id"),
	"conversations":     strings.Fields("id app_id app_model_config_id model_provider override_model_configs model_id mode name summary inputs introduction system_instruction system_instruction_tokens status invoke_from from_source from_end_user_id from_account_id read_at read_account_id dialogue_count created_at updated_at"),
	"workflow_runs":     strings.Fields("id tenant_id app_id workflow_id type triggered_from version graph inputs status outputs error elapsed_time total_tokens total_steps created_by_role created_by created_at finished_at exceptions_count"),
	"message_feedbacks": strings.Fields("id app_id conversation_id message_id rating content from_source from_end_user_id from_account_id created_at updated_at"),
	"workflow_app_logs": strings.Fields("id tenant_id app_id workflow_id workflow_run_id created_from created_by_role created_by created_at"),
}

func backupRecord(table, body string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &fields); err != nil || fields == nil {
		return nil, errLogSnapshot
	}
	if cols, ok := logBackupFields[table]; ok {
		row := make(map[string]json.RawMessage, len(cols))
		for _, name := range cols {
			val, ok := fields[name]
			if !ok {
				return nil, errLogSnapshot
			}
			row[name] = val
		}
		fields = row
	} else {
		switch table {
		case "message_files", "message_chains", "message_agent_thoughts", "dataset_retriever_resources", "workflow_node_executions":
		default:
			return nil, errLogSnapshot
		}
	}
	for col, v := range fields {
		if table == "workflow_runs" && (col == "graph" || col == "inputs" || col == "outputs") || table == "messages" && col == "message_metadata" {
			var nested string
			if json.Unmarshal(v, &nested) != nil {
				return nil, errLogSnapshot
			}
			if nested == "" {
				nested = "{}"
			}
			if !json.Valid([]byte(nested)) {
				return nil, errLogSnapshot
			}
			fields[col] = json.RawMessage(nested)
		} else if strings.HasSuffix(col, "_at") && string(v) != "null" {
			var stamp string
			if json.Unmarshal(v, &stamp) != nil {
				return nil, errLogSnapshot
			}
			t, err := time.Parse("2006-01-02T15:04:05", stamp)
			if err != nil {
				return nil, errLogSnapshot
			}
			fields[col], _ = json.Marshal(archive.ISO(t))
		}
	}
	return json.Marshal(fields)
}

type LogBackups interface {
	Create(context.Context, string, []byte) error
	Read(context.Context, string, int64) ([]byte, error)
}

func writeLogBackup(ctx context.Context, storage LogBackups, tenant, table string, rows []json.RawMessage, at time.Time) error {
	if len(rows) == 0 || storage == nil {
		return errLogSnapshot
	}
	body, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	key := fmt.Sprintf("free_plan_tenant_expired_logs/%s/%s/%s-%d.%09d.json", tenant, table, at.UTC().Format(time.DateOnly), at.Unix(), at.Nanosecond())
	if err = storage.Create(ctx, key, body); err != nil {
		return err
	}
	check, err := storage.Read(ctx, key, int64(len(body)))
	if err != nil {
		return err
	}
	if !bytes.Equal(body, check) {
		return errors.New("free-plan log backup readback mismatch")
	}
	return nil
}
