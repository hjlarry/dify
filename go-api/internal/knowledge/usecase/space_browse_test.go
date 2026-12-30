package usecase

import (
	"encoding/json"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"testing"
)

func TestSpaceDrivePreviewBounds(t *testing.T) {
	for v, want := range map[any]int64{nil: 200, true: 200, "2": 200, json.Number("1.0"): 200, json.Number("-3"): 1, 0: 1, int64(6): 6, 201: 200} {
		got := drivePreviewRequest(domain.Object{"max_keys": v, "prefix": 2, "bucket": true, "next_page_parameters": domain.Object{"page": 2}})
		if got["max_keys"] != want || got["prefix"] != "" || got["bucket"] != nil || got["next_page_parameters"].(domain.Object)["page"] != 2 {
			t.Fatalf("%v: %v", v, got)
		}
	}
	group := domain.Object{"bucket": "文"}
	bucket := previewFiles(nil, group)[0].(domain.Object)
	if bucket["type"] != "bucket" || bucket["provider_item_id"] != `["\u6587",""]` {
		t.Fatal(bucket)
	}
	group["files"] = []any{domain.Object{"id": "A", "type": "text/plain"}, domain.Object{"id": "B"}}
	rows := previewFiles(make([]any, 199), group)
	if len(rows) != 200 || rows[199].(domain.Object)["mime_type"] != "text/plain" {
		t.Fatal(rows)
	}
	rows = previewDocuments(make([]any, 199), domain.Object{"pages": []any{domain.Object{"page_id": "1"}, domain.Object{"page_id": "2"}}}, "docs")
	if len(rows) != 200 || rows[199].(domain.Object)["provider_item_id"] != `["docs","1"]` {
		t.Fatal(rows)
	}
}
