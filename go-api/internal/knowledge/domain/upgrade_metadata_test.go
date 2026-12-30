package domain

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestUpgradeMetadata(t *testing.T) {
	config := Object{"metadata_fields": []any{Object{"name": "city", "type": "string"}, Object{"name": "document_name", "type": "string"}, Object{"name": "time", "type": "time"}, Object{"name": "absent", "type": "number"}}}
	for raw, want := range map[any]any{
		nil: nil, 0: "1970-01-01T00:00:00Z", json.Number("-0.000001"): "1969-12-31T23:59:59.999999Z", json.Number("1735689600.25"): "2025-01-01T00:00:00.250000Z",
		-62135596800.0: "0001-01-01T00:00:00Z", 1.9999999: "1970-01-01T00:00:02Z",
	} {
		got, err := UpgradeMetadata(config, Object{"city": "Beijing", "document_name": "old", "uploader": "owner", "unknown": "skip", "time": raw})
		if err != nil || !reflect.DeepEqual(got, Object{"city": "Beijing", "time": want}) {
			t.Fatal(raw, got, err)
		}
	}
	for _, raw := range []any{"1", true, -62135596801.0, 253402300800.0, Object{}} {
		if _, err := UpgradeMetadata(config, Object{"time": raw}); err == nil {
			t.Fatal(raw)
		}
	}
	if got := UpgradeProviderItem("notion_import", Object{"workspace_id": "空间", "notion_page_id": "页面"}); got != `["\u7a7a\u95f4","\u9875\u9762"]` {
		t.Fatal(got)
	}
	if UpgradeProviderItem("website_crawl", Object{"url": "abc"}) != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("URL fingerprint")
	}
}
