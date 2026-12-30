package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestOpenMCPDispatch(t *testing.T) {
	o := allOpenOps(t)
	calls := 0
	for name, op := range o.ops {
		o.routes[name] = func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Method != op.Method || r.Host != "api.test" || r.TLS == nil || r.Header.Get(catalogHeader) != o.fingerprint || r.Header.Get("Authorization") != "Bearer from-parent" || r.Header.Get("X-Trace-Id") != "trace" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Inner-Api-Key") != "" || r.Header.Get("X-Dify-Stream-Result") != "job" || r.Header.Get("X-Dify-File-Result") != "transfer" {
				t.Error(name, r.Method, r.Header)
			}
			if op.Kind == "sse" {
				if r.Header.Get("X-Dify-Job-Wait-Seconds") != "0" || r.Header.Get("Idempotency-Key") != "start-1" {
					t.Error(name, r.Header)
				}
			} else if r.Header.Get("Idempotency-Key") != "" {
				t.Error(name, "leaked header")
			}
			if op.Method == "GET" || op.Method == "DELETE" {
				if !slices.Equal(r.URL.Query()["extra"], []string{"x+%/文", "False"}) {
					t.Error(name, r.URL)
				}
			} else {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 1 || body["extra"] == nil {
					t.Error(name, body, err)
				}
			}
			w.WriteHeader(201)
		}
	}
	o.Register(http.NewServeMux())
	r := httptest.NewRequest("POST", "https://api.test/openapi/v1/mcp", nil)
	r.Header.Set("Authorization", "Bearer from-parent")
	r.Header.Set("Cookie", "session=ignored")
	r.Header.Set("X-Inner-Api-Key", "ignored")
	r.Header.Set("X-Trace-Id", "trace")
	r.Header.Set("Idempotency-Key", "ignored")
	catalog := o.callableOps("")
	for name, op := range catalog {
		fields := map[string]any{"extra": []any{"x+%/文", nil, false}}
		for k, bind := range op.Bind {
			if bind == "path" {
				fields[k] = "example-文%2F+value"
			}
			if bind == "path" && (k == "provider" || k == "plugin_id") {
				fields[k] = "org/plugin/provider"
			}
		}
		if op.Kind == "sse" {
			fields["idempotency_key"] = "start-1"
			fields["wait_seconds"] = json.Number("0")
		}
		result, err := o.invokeOperation(r, name, fields)
		if result == nil || result.status != 201 || err != "" {
			t.Error(name, err)
		}
	}
	if calls != len(catalog) {
		t.Error("calls", calls, len(catalog))
	}
	calls = 0
	for _, tc := range []struct {
		name  string
		input map[string]any
		want  string
	}{
		{"delete.account.session", map[string]any{}, "session_id: expected a string"},
		{"delete.account.session", map[string]any{"session_id": true}, "session_id: expected a string"},
		{"delete.account.session", map[string]any{"session_id": "a?b"}, "may not contain"},
		{"delete.account.session", map[string]any{"session_id": "self"}, "does not address"},
		{"delete.account.session", map[string]any{"session_id": "../sessions/self"}, "does not address"},
		{"delete.account.session", map[string]any{"session_id": "a/b"}, "does not address"},
		{"describe.model_provider", map[string]any{"workspace_id": "x", "provider": "org/models/settings"}, "does not address"},
		{"run.console_app.workflow", map[string]any{"app_id": "x", "idempotency_key": "one\r\ntwo"}, "use printable ASCII"},
		{"run.console_app.workflow", map[string]any{"app_id": "x", "wait_seconds": "无"}, "use printable ASCII"},
	} {
		if out, err := o.invokeOperation(r, tc.name, tc.input); out != nil || !strings.Contains(err, tc.want) {
			t.Errorf("%s %s wanted %s", tc.name, err, tc.want)
		}
	}
	if calls != 0 {
		t.Error("refused input ran handlers", calls)
	}
}
