package httpserver

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenBody(t *testing.T) {
	for _, tc := range []struct {
		input  string
		code   int
		detail string
		value  bool
	}{
		{`{"enabled":"YeS"}`, 200, "", true},
		{`{"enabled":"off"}`, 200, "", false},
		{`{"enabled":1.0}`, 200, "", true},
		{`{"enabled":false}`, 200, "", false},
		{`{"enabled":[]}`, 422, "bool_type", false},
		{`{"enabled":"enabled"}`, 422, "bool_parsing", false},
		{`{"enabled":true,"unused":2}`, 422, "extra_forbidden", false},
		{`["enabled"]`, 422, "model_type", false},
		{`[]`, 422, "missing", false},
		{`null`, 422, "missing", false},
		{`{`, 422, "missing", false},
		{`{"enabled":true} {}`, 422, "missing", false},
		{`{"enabled":true}` + strings.Repeat(" ", 65), 413, "request_entity_too_large", false},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("PATCH", "/", strings.NewReader(tc.input))
		b, ok := ReadOpenBody(w, r, "Switch", 64)
		if ok {
			enabled := b.Bool("enabled", true)
			ok = b.Valid(w)
			if ok && (enabled == nil || *enabled != tc.value) {
				t.Fatal(tc.input, enabled)
			}
		}
		if ok != (tc.code == 200) || w.Code != tc.code || !strings.Contains(w.Body.String(), tc.detail) {
			t.Fatal(tc.input, w.Code, w.Body.String())
		}
	}
}

func TestOpenIntegerSeparators(t *testing.T) {
	for raw, want := range map[string]int{"1_2": 12, " -1_00.0 ": -100, "+0_1_2": 12, "00_0": 0} {
		if n, err := OpenInteger(raw); err != nil || n != want {
			t.Errorf("%q: %d %v", raw, n, err)
		}
	}
	for _, raw := range []string{"_1", "1_", "1__2", "-_1", "1_.0", "1.0_0", "0x1_0", "1_ 2"} {
		if _, err := OpenInteger(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}
