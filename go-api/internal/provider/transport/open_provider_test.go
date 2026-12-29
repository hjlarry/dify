package transport

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenCredentialForm(t *testing.T) {
	field := object{"variable": "region", "type": "select", "required": true,
		"label": object{"zh_Hans": "区域", "en_US": "Region"}, "placeholder": object{"en_US": "Choose a region"},
		"options": []any{object{"value": "east", "description": "internal"}},
		"show_on": []any{object{"variable": "kind", "value": "hosted", "extra": "internal"}},
		"default": "internal", "help": "internal",
	}
	got := credentialForm(object{"credential_form_schemas": []any{field}}, "zh_Hans")
	if len(got) != 1 || got[0]["label"] != "区域" || got[0]["placeholder"] != "Choose a region" || got[0]["options"].([]string)[0] != "east" || got[0]["show_on"].([]object)[0]["variable"] != "kind" {
		t.Fatal(got)
	}
	b, err := json.Marshal(got)
	if err != nil || strings.Contains(string(b), "internal") {
		t.Fatal("form leaked implementation details", err)
	}
}
