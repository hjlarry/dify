package apispec

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The JSON files are the full 1.21.1 ApiToolManageService.parser_api_schema
// responses for the adjacent YAML inputs, with no network or credentials.
func TestAPISchemaParity(t *testing.T) {
	canonical := func(raw []byte) []byte {
		t.Helper()
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		out, _ := json.Marshal(v)
		return out
	}
	for _, name := range []string{"library", "legacy"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/" + name + ".yaml")
			if err != nil {
				t.Fatal(err)
			}
			ref, err := os.ReadFile("testdata/" + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			res, err := Parse(string(raw), "", nil)
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			want, got := canonical(ref), canonical(data)
			if !bytes.Equal(want, got) {
				n := 0
				for n < min(len(got), len(want)) && want[n] == got[n] {
					n++
				}
				t.Fatalf("at byte %d want %.140s got %.140s", n, want[n:], got[n:])
			}
			if name == "library" {
				if res.Description != "Library" || bytes.Index(data, []byte("multipart/form-data")) > bytes.Index(data, []byte("application/json")) {
					t.Fatal("server or content order")
				}
				res, err = Parse(`{"api":{"type":"openapi","url":"https://docs.example.net/tools"}}`, "staging", func(url string) (string, error) {
					if url != "https://docs.example.net/tools" {
						t.Error(url)
					}
					return string(raw), nil
				})
				if err != nil || res.SchemaType != "openai_plugin" || res.Operations[0]["server_url"] != "https://test.example.net/z/{id}" {
					t.Fatal("manifest or environment", err)
				}
			}
		})
	}
}

func TestAPISchemaValidation(t *testing.T) {
	for _, raw := range []string{"", "[]", "{}", "&a [*a]", "1\n---\n2",
		`{"servers":[{"url":"https://demo.net"}],"paths":{"/q":{"get":{"parameters":[{"$ref":"https://demo.net/other"}]}}}}`,
		`{"swagger":"2.0","host":"demo.net","paths":{"/q":{"get":{}}}}`,
	} {
		if _, err := Parse(raw, "", nil); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	raw := `{"servers":[{"url":"https://demo.net/"}],"paths":{"/":{"get":{"parameters":[{"name":"ids","schema":{"type":"array","default":[1]}}]}}}}`
	res, err := Parse(raw, "", nil)
	if err != nil || res.Operations[0]["operation_id"] != "<root>_get" {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(res.Operations[0]["parameters"])
	if !strings.Contains(string(encoded), `"default":null`) {
		t.Error("complex default exposed")
	}
}
