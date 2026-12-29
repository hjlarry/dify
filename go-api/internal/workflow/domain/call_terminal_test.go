package domain

import (
	"encoding/json"
	"testing"
)

func TestCallTerminalFormat(t *testing.T) {
	v := CallTerminal{Key: "native:2", Status: "succeeded", Output: true}
	if fp, err := v.Fingerprint(); err != nil || fp != "bb3d78d637eaf36173310ca96a6c71727c7d969db3d4f9f77c2f7575deaf221f" {
		t.Fatal(fp, err)
	}
	formats := map[string]any{"json_object": map[string]any{}, "json_array": []any{}, "text": "123", "number": json.Number("1.0"), "boolean": true, "": nil}
	for kind, item := range formats {
		v.Output = item
		for name := range formats {
			if v.Matches(name) != (name == "" || name == kind) {
				t.Errorf("kind %q format %q", kind, name)
			}
		}
	}
}
