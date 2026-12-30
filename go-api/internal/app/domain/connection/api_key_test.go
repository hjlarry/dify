package connection

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestPersonalKeySchema(t *testing.T) {
	key := provider.Object{"type": "secret-input", "name": "key", "label": provider.Object{"en_US": "Key"}, "required": true, "default": "secret", "private": "hidden"}
	tool := provider.ToolProvider{Declaration: provider.Object{"credentials_schema": []any{
		key, provider.Object{"type": "text-input", "name": "tag", "default": true}, provider.Object{"type": "boolean", "name": "active", "default": false},
		provider.Object{"type": "select", "name": "region", "options": []any{provider.Object{"value": "us", "label": provider.Object{"en_US": "US"}}}, "default": "us"},
	}}}
	fields, err := KeySchema(tool)
	if err != nil {
		t.Fatal(err)
	}
	buf, _ := json.Marshal(fields)
	if len(fields) != 4 || fields[0]["label"].(provider.Object)["pt_BR"] != "Key" || fields[0]["default"] != nil || strings.Contains(string(buf), "hidden") || key["default"] != "secret" {
		t.Fatal(string(buf))
	}
	for _, raw := range []provider.Credentials{{}, {"key": nil}, {"key": ""}, {"key": "***"}, {"key": "ok", "active": 1}, {"key": "ok", "unknown": true}, {"key": "ok", "region": "other"}} {
		if _, err = NormalizeKey(tool, raw); !errors.Is(err, ErrCredentials) {
			t.Fatal(raw, err)
		}
	}
	form := provider.Credentials{"key": "**visible", "region": nil}
	got, err := NormalizeKey(tool, form)
	if err != nil || got["active"] != false || got["region"] != "us" || got["tag"] != "True" || form["region"] != nil {
		t.Fatal(got, err)
	}
	key["multiple"] = true
	if _, err = KeySchema(tool); !errors.Is(err, ErrConfiguration) {
		t.Fatal(err)
	}
}
