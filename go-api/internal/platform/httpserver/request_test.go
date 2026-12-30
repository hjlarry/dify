package httpserver

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelValidation(t *testing.T) {
	const missing = `[{"type": "missing", "loc": ["name"], "msg": "Field required"}]`
	for _, test := range []struct{ method, path, header, body, want string }{
		{"POST", "/", "application/json", "{", missing},
		{"POST", "/", "text/plain", `{"name":"ignored"}`, missing},
		{"POST", "/", "application/json", "{}{}", missing},
		{"POST", "/", "application/json", "false", missing},
		{"POST", "/", "application/json", "[1]", `[{"type": "model_type", "loc": [], "msg": "Input should be a valid dictionary or instance of Form"}]`},
		{"POST", "/", "application/json", `{"name":["private"],"to":[0]}`, `[{"type": "string_type", "loc": ["name"], "msg": "Input should be a valid string"}, {"type": "string_type", "loc": ["to", 0], "msg": "Input should be a valid string"}]`},
		{"POST", "/", "application/test+json", `{"name":"first","ignore":42}`, ""},
		{"GET", "/?name=first&name=other", "", "", ""},
		{"DELETE", "/?name=first", "application/json", `{"name":"other"}`, ""},
		{"DELETE", "/", "application/json", `{"name":"first"}`, ""},
	} {
		r := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
		r.Header.Set("Content-Type", test.header)
		w := httptest.NewRecorder()
		b, ok := ReadModel(w, r, "Form", 256)
		if ok {
			v := b.String("name", true, 0)
			if _, bad := b.Take("to", false); bad {
				b.RejectAt([]any{"to", 0}, "string_type", "Input should be a valid string")
			}
			if b.ValidModel(w) {
				if test.want != "" || v == nil || *v != "first" {
					t.Fatal("wrong field", test)
				}
				continue
			}
		}
		var result map[string]any
		if w.Code != 422 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["code"] != "unprocessable_entity" || result["message"] != test.want {
			t.Fatalf("%+v got %s", test, w.Body)
		}
	}
}

func TestStrictModelIssues(t *testing.T) {
	root := &OpenBody{fields: map[string]any{"unknown": "sensitive value"}}
	root.StrictObject([]any{"list", 0}, map[string]any{"a": false, "nested": "sensitive value"}, func(b *OpenBody) { b.String("a", true, 0); b.String("missing", true, 0) })
	w := httptest.NewRecorder()
	if root.ValidStrictModel(w) || w.Code != 422 {
		t.Fatal(w.Code)
	}
	var response struct{ Message string }
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	var issues []InvalidInput
	if err := json.Unmarshal([]byte(response.Message), &issues); err != nil || len(issues) != 4 ||
		issues[0].Type != "string_type" || issues[1].Type != "missing" || issues[1].Loc[1] != float64(0) ||
		issues[2].Loc[2] != "nested" || issues[3].Loc[0] != "unknown" || strings.Contains(response.Message, "sensitive value") {
		t.Fatal(err, issues)
	}
}
