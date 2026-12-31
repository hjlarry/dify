package adapter

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

func TestArchiveParquet(t *testing.T) {
	for _, table := range archive.TableNames() {
		t.Run(table, func(t *testing.T) {
			columns := archive.Columns(table)
			raw := map[string]any{}
			for _, col := range columns {
				raw[col] = nil
			}
			raw["id"] = "fb225c5d-8fad-422e-83ad-6bde55dfd57a"
			raw["created_at"] = "2025-01-02T03:04:05.000001"
			if table == "workflow_runs" {
				raw["total_tokens"] = int64(9007199254740993)
				raw["elapsed_time"] = 0.12347
				raw["outputs"] = "一\n二"
			}
			b, _ := json.Marshal(raw)
			record, err := archive.DecodeRecord(table, string(b))
			if err != nil || record["created_at"] != time.Date(2025, 1, 2, 3, 4, 5, 1000, time.UTC) {
				t.Fatal(record, err)
			}
			if table == "workflow_runs" && record["total_tokens"] != int64(9007199254740993) {
				t.Fatal(record)
			}
			for _, count := range []int{0, 129} {
				var buf, csv bytes.Buffer
				input := make([]archive.Record, count)
				for i := range input {
					input[i] = record
				}
				if err := encodeArchiveTable(t.Context(), &buf, table, input); err != nil {
					t.Fatal(err)
				}
				n := int64(buf.Len())
				rows, err := decodeArchiveTable(t.Context(), bytes.NewReader(buf.Bytes()), n, table, int64(count))
				if err != nil || len(rows) != count {
					t.Fatal(err, len(rows))
				}
				for _, row := range rows {
					if !maps.Equal(row, record) {
						t.Fatal(row)
					}
				}
				if _, err := decodeArchiveTable(t.Context(), bytes.NewReader(buf.Bytes()), n, table, int64(count+1)); err == nil {
					t.Fatal("accepted wrong row count")
				}
				wrote, err := writeArchiveTable(t.Context(), bytes.NewReader(buf.Bytes()), n, func() (io.Writer, error) { return &csv, nil }, true)
				if err != nil || wrote != (count > 0) {
					t.Fatal(wrote, err)
				}
				if count > 0 && !strings.HasPrefix(csv.String(), `"`+strings.Join(columns, `","`)+"\"\n") {
					t.Fatal("unexpected CSV header")
				}
			}
			record["created_at"] = "2025"
			if err := encodeArchiveTable(t.Context(), io.Discard, table, []archive.Record{record}); err == nil {
				t.Fatal("accepted wrong physical type")
			}
			raw["new_field"] = "unknown"
			b, _ = json.Marshal(raw)
			if _, err := archive.DecodeRecord(table, string(b)); err == nil {
				t.Fatal("dropped a new column")
			}
		})
	}
}
