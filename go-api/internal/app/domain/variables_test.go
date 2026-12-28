package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVariablePatchByIdentity(t *testing.T) {
	current, err := ParseVariables(`{"old":{"id":"s","name":"old","value_type":"secret","value":"ciphertext"},"drop":{"id":"d","name":"drop","value_type":"string","value":"x"},"keep":{"id":"k","name":"keep","value_type":"integer","value":9007199254740993}}`)
	if err != nil {
		t.Fatal(err)
	}
	patch := PatchVariables{Deleted: []string{"d"}, Upserts: []Variable{
		{ID: "s", Name: "new", Type: "secret", Value: Mask},
		{ID: "str", Name: "greeting", Type: "string", Value: "你好"},
	}}
	merged, err := current.Merge(patch, nil)
	if err != nil || len(merged) != 3 || merged[0].Name != "new" || merged[0].Value != "ciphertext" || merged[1].Name != "keep" || merged[2].Name != "greeting" {
		t.Fatal(merged, err)
	}
	b, err := merged.Serialize()
	if err != nil || !strings.Contains(b, "9007199254740993") {
		t.Fatal(b, err)
	}
	public := merged.Public()
	if public[0].Value != Mask || public[1].Type != "number" || merged[1].Type != "integer" || merged[0].Value != "ciphertext" {
		t.Fatal(public)
	}
	for _, bad := range []PatchVariables{
		{Upserts: []Variable{patch.Upserts[1], patch.Upserts[1]}},
		{Upserts: patch.Upserts, Deleted: []string{"s"}},
		{Deleted: []string{"d", "d"}},
		{Upserts: []Variable{{ID: "unknown", Name: "new", Type: "secret", Value: Mask}}},
		{Upserts: []Variable{{ID: "new", Name: "keep", Type: "number", Value: json.Number("5")}}},
	} {
		if _, err := current.Merge(bad, nil); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}
