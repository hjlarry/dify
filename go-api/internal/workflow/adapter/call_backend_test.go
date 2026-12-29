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
			fmt.Fprintf(w, `{"run_id":%q,"status":"succeeded"}`, callTestRun)
		case "/internal/runs/" + callTestRun + "/events":
			if r.URL.Query().Get("after") != "1-1" || r.URL.Query().Get("limit") != "100" {
				t.Error(r.URL)
			}
			fmt.Fprintf(w, `{"run_id":%[1]q,"events":[{"id":"2-0","run_id":%[1]q,"type":"pydantic_ai_event","data":{},"agent_message_delta":"好"},{"id":"2-1","run_id":%[1]q,"type":"run_succeeded","data":{"output":"好","session_snapshot":{}}}],"next_cursor":"2-1"}`, callTestRun)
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
		client := testAgent(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); fmt.Fprint(w, tc.body) }, 0)
		page, err := client.CallEvents(t.Context(), callTestRun, "0-0")
		if !errors.Is(err, tc.want) || len(page.Events) != 0 || page.Next != "" {
			t.Fatal(tc, err, page)
		}
	}
}
