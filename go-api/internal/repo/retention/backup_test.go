package retention

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestFreePlanBackupFormat(t *testing.T) {
	for table, fields := range logBackupFields {
		source := map[string]any{"connection_context": "do not publish", "extra": 123}
		for _, key := range fields {
			source[key] = nil
		}
		source["created_at"] = "2025-06-07T11:12:13.123"
		source["id"] = "test"
		if table == "messages" {
			source["message_metadata"] = `{"test":"雪"}`
		}
		if table == "workflow_runs" {
			source["graph"] = `{"answer":9007199254740993}`
		}
		body, _ := json.Marshal(source)
		row, err := backupRecord(table, string(body))
		if err != nil {
			t.Fatal(table, err)
		}
		var got map[string]json.RawMessage
		if json.Unmarshal(row, &got) != nil || len(got) != len(fields) || got["extra"] != nil || string(got["created_at"]) != `"2025-06-07T11:12:13.123000"` {
			t.Fatal(table, string(row))
		}
		if table == "workflow_runs" && (string(got["graph"]) != `{"answer":9007199254740993}` || string(got["inputs"]) != "{}") {
			t.Fatal(string(row))
		}
		if table == "messages" && string(got["message_metadata"]) != `{"test":"雪"}` {
			t.Fatal(string(row))
		}
	}
	for _, s := range []string{"", "{}", "null"} {
		if _, err := backupRecord("messages", s); !errors.Is(err, errLogSnapshot) {
			t.Fatal(s, err)
		}
	}
}

type alteredLog struct{ blob.Local }

func (s alteredLog) Read(ctx context.Context, key string, limit int64) ([]byte, error) {
	data, err := s.Local.Read(ctx, key, limit)
	if err == nil {
		data[0] = '-'
	}
	return data, err
}

func TestFreePlanBackupVerify(t *testing.T) {
	store := blob.Local{Root: t.TempDir()}
	now := time.Date(2025, 6, 7, 11, 12, 13, 123000, time.UTC)
	ctx := t.Context()
	rows := []json.RawMessage{json.RawMessage(`{"id":"one"}`)}
	if err := writeLogBackup(ctx, store, "test", "messages", rows, now); err != nil {
		t.Fatal(err)
	}
	keys, err := store.ListTree(ctx, "free_plan_tenant_expired_logs/test/messages")
	if err != nil || len(keys) != 1 || !bytes.Contains([]byte(keys[0]), []byte("2025-06-07-")) {
		t.Fatal(keys, err)
	}
	if err = writeLogBackup(ctx, store, "test", "messages", rows, now); err == nil {
		t.Fatal("replaced a previous backup")
	}
	if err = writeLogBackup(ctx, alteredLog{store}, "test", "messages", rows, now.Add(time.Second)); err == nil {
		t.Fatal("corrupt readback")
	}
}
