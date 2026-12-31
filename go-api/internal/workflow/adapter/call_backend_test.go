package adapter

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const callTestRun = "00112233445546778899aabbccddeeff"

func TestCallBackendRead(t *testing.T) {
	ctx := t.Context()
	client := testAgent(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer secret" || r.Header.Get("Accept") != "application/json" {
			t.Error("invalid request")
		}
		switch r.URL.Path {
		case "/internal/runs/admissions/470d8d3a70d2e0c3cda408d46012533f132b67909e60a5df37c05d39fb39b0fc":
			_, _ = fmt.Fprintf(w, `{"run_id":%q,"status":"succeeded"}`, callTestRun)
		case "/internal/runs/" + callTestRun + "/events":
			if r.URL.Query().Get("after") != "1-1" || r.URL.Query().Get("limit") != "100" {
				t.Error(r.URL)
			}
			_, _ = fmt.Fprintf(w, `{"run_id":%[1]q,"events":[{"id":"2-0","run_id":%[1]q,"type":"pydantic_ai_event","data":{},"agent_message_delta":"好"},{"id":"2-1","run_id":%[1]q,"type":"run_succeeded","data":{"output":"好","session_snapshot":{}}}],"next_cursor":"2-1"}`, callTestRun)
		default:
			http.NotFound(w, r)
		}
	}, 0)
	w := domain.CallWork{CallPermit: domain.CallPermit{ID: "00112233-4455-4677-8899-aabbccddeeff"}, Record: domain.CallRecord{Target: domain.CallTarget{Kind: "dify"}}}
	id, err := client.FindAdmission(ctx, w.AdmissionKey())
	if err != nil || id != callTestRun {
		t.Fatal(id, err)
	}
	page, err := client.CallEvents(ctx, id, "1-1")
	if err != nil || page.Next != "2-1" || len(page.Events) != 2 || page.Events[0].Delta != "好" || !page.Events[1].Terminal() {
		t.Fatal(page, err)
	}
	w.Record.Target.Kind = "temporary"
	if id, err = client.FindAdmission(ctx, w.AdmissionKey()); err != nil || id != "" {
		t.Fatal(id, err)
	}
}

func TestCallBackendIsolation(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
		want   error
	}{
		{`{"run_id":"other","events":[]}`, 200, domain.ErrAgentRunMismatch},
		{`{"run_id":"` + callTestRun + `","events":[{"run_id":"other","type":"run_cancelled"}]}`, 200, domain.ErrAgentRunMismatch},
		{`{"run_id":"` + callTestRun + `","events":null}`, 200, domain.ErrAgentStream},
		{`{"run_id":"` + callTestRun + `","events":[{"run_id":"` + callTestRun + `","type":"run_succeeded","data":{"output":"no snapshot"}}]}`, 200, domain.ErrAgentStream},
		{"bad", 200, domain.ErrAgentUnavailable}, {"gone", 404, domain.ErrAgentMissing}, {"retry", 500, domain.ErrAgentUnavailable},
	} {
		client := testAgent(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); _, _ = fmt.Fprint(w, tc.body) }, 0)
		page, err := client.CallEvents(t.Context(), callTestRun, "0-0")
		if !errors.Is(err, tc.want) || len(page.Events) != 0 || page.Next != "" {
			t.Fatal(tc, err, page)
		}
	}
}
func TestNativeTerminalFingerprint(t *testing.T) {
	const prefix = `{"id":"1-0","run_id":"123456781234123412341234567890ab","created_at":"2025-12-01T00:00:00Z",`
	// SHA-256 of dify-agent's model_dump_json(exclude={"created_at"}).
	for _, tc := range []struct{ event, want string }{
		{`"type":"run_succeeded","data":{"output":{"b":"汉字<>","a":10},"session_snapshot":{"schema_version":2,"layers":{}},"usage":null}}`, "87a36ba81aa1a6ef7c9467eececfa32875e22db4c235d4aa20daed7de851143b"},
		{`"type":"run_failed","data":{"error":"err","error_type":null,"reason":null,"session_snapshot":null,"usage":null}}`, "ebf37e31cede97f3af490361ac36d542c662a64d20be3e7b4ec0c5b5d1ee2798"},
		{`"type":"run_cancelled","data":{"reason":null,"message":null,"session_snapshot":null,"usage":null}}`, "2dc3018b0504a6377da72b0ee741bea1dda373f4ffe3e06d4fb8b67ead909a39"},
	} {
		if got := terminalFingerprint([]byte(prefix + tc.event)); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
}
