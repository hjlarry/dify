package transport

import (
	"encoding/json"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestDriveInput(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  string
	}{
		{nil, ""}, {"root", "root"}, {true, "True"}, {json.Number("32"), "32"},
		{[]any{"a", nil, false}, "['a', None, False]"}, {fields{"key": "value"}, "{'key': 'value'}"},
	} {
		got, ok := driveInput(provider.DriveDownload, fields{"id": "x", "bucket": tc.value})
		if !ok || got["bucket"] != tc.want {
			t.Fatal(tc, got)
		}
	}
	for _, bad := range []fields{{"bucket": true}, {"max_keys": nil}, {"prefix": 3}, {"next_page_parameters": []any{}}} {
		if _, ok := driveInput(provider.DriveBrowse, bad); ok {
			t.Fatal(bad)
		}
	}
}
