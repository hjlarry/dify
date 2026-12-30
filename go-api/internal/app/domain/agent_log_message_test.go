package domain

import "testing"

func TestAgentMonitorStopMetadata(t *testing.T) {
	for _, tc := range []struct{ state, reason, meta, want, display string }{
		{"normal", "", "{}", "success", ""},
		{"error", "native_run_failed", `{"agent_stop_confirmed":true}`, "failed", "The Agent execution failed."},
		{"normal", "native_run_stopped", "", "stopped", "The Agent execution was stopped."},
		{"normal", "", `{"agent_stop_confirmed":true,"agent_stop_requested":"yes"}`, "success", ""},
		{"paused", "", `{"agent_stop_requested":true}`, "paused", "A stop was requested for this Agent run."},
		{"normal", "failure", "invalid", "failed", "failure"},
	} {
		status, reason := AgentMessageOutcome(tc.state, &tc.reason, tc.meta)
		if status != tc.want || *reason != tc.display {
			t.Fatal(tc, status, *reason)
		}
	}
	v := WorkflowLogMessage("title", "broken", `{"z":1,"a":[1,2]}`, `{"agent_log":{"agent_backend":{"usage":{"prompt_tokens":"2","completion_tokens":3}}}}`, 1.0)
	if v["query"] != "title" || v["answer"] != `{"z": 1, "a": [1, 2]}` || v["total_tokens"] != int64(5) {
		t.Fatal(v)
	}
}

func TestAgentMonitorExchange(t *testing.T) {
	inputs := `{"agent_backend_request":{"composition":{"layers":[{"name":"user_prompt","config":{"text":" last "}},{"name":"workflow_user_prompt","config":{"user":" middle "}},{"name":"workflow_node_job_prompt","config":{"user":"first"}}]}}}`
	q, a := AgentNodeExchange("title", inputs, `{"z":"\u597d","a":1.0}`)
	if q != "first\n\nmiddle\n\nlast" || a != `{"z": "好", "a": 1.0}` {
		t.Fatal(q, a)
	}
}
