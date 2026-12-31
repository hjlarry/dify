package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCallLogStatus(t *testing.T) {
	reason := "transport:retry"
	if got := LogReason(&reason); got == nil || *got != reason {
		t.Fatal(got)
	}
	for _, unsafe := range []string{"provider response token=demo", "123", strings.Repeat("x", 97), "ok\n"} {
		if got := LogReason(&unsafe); got == nil || *got != "execution_reason_unavailable" {
			t.Fatal(unsafe)
		}
	}
	s := CallLogStatus{Lifecycle: "running"}
	if s.Reply(false) != "pending" || s.Reply(true) != "received" {
		t.Fatal(s)
	}
	ended := "2026-01-01T00:00:00Z"
	s.WaitEnded = &ended
	if s.Reply(false) != "no_reply" {
		t.Fatal(s)
	}
	s.Lifecycle = "failed"
	if status, failure := s.Messages(); status == "" || failure != "" {
		t.Fatal(status, failure)
	}
	reason = "native_model_provider_timeout"
	s.Reason = &reason
	if status, failure := s.Messages(); !strings.Contains(status, "timed out") || status != failure {
		t.Fatal(status, failure)
	}
}

func TestCallLogInputGap(t *testing.T) {
	reason := "parent_input_unavailable"
	status := CallLogStatus{Lifecycle: "succeeded", Reason: &reason}
	raw := []byte(`[{"reason":"parent_input_unavailable","completed_work":"ok","missing_input":"text","artifacts":[{"password":"secret"}]}]`)
	encoded, _ := json.Marshal(string(raw))
	for _, value := range [][]byte{raw, encoded} {
		gap := status.InputGap(value)
		if gap == nil || gap.Missing != "text" || gap.Artifacts[0].(map[string]any)["password"] != callRedacted {
			t.Fatal(gap)
		}
	}
	for _, entry := range []CallLogStatus{{Lifecycle: "failed", Reason: &reason}, {Lifecycle: "succeeded"}} {
		if entry.InputGap(raw) != nil {
			t.Fatal(entry)
		}
	}
	if status.InputGap([]byte(`{"reason":"parent_input_unavailable","completed_work":"ok"}`)) != nil {
		t.Fatal("incomplete gap")
	}
	safe := PublicLogValue([]byte(`{"message":"recorded"}`), []byte(`{"message":"original"}`))
	if safe.(map[string]any)["message"] != "recorded" {
		t.Fatal(safe)
	}
	legacy := PublicLogValue(nil, []byte(`{"secret":"private","count":99999999999999999}`)).(map[string]any)
	if legacy["secret"] != callRedacted || legacy["count"] != json.Number("99999999999999999") {
		t.Fatal(legacy)
	}
}

func TestCallLogPartial(t *testing.T) {
	var log PartialCallLog
	if v, h := log.Result(); v != nil || h != nil {
		t.Fatal(v, h)
	}
	for i, chunk := range []string{"中文 ", "Bearer a", "bc123", " end"} {
		b, _ := json.Marshal(map[string]any{"text": chunk})
		log.Append(int32(i+1), b)
	}
	v, h := log.Result()
	if v.(map[string]any)["text"] != "中文 Bearer [redacted] end" || !h[2] || !h[3] || len(h) != 2 {
		t.Fatal(v, h)
	}
	var tail PartialCallLog
	tail.Append(5, []byte(`{"text":"[redacted]"}`))
	tail.Append(7, []byte(`{"text":"abcdef"}`))
	v, h = tail.Result()
	if v.(map[string]any)["text"] != callRedacted || !h[7] {
		t.Fatal(v, h)
	}
	var limited PartialCallLog
	limited.Append(1, []byte(`{"text":"`+strings.Repeat("字", 20000)+`"}`))
	limited.Append(2, []byte(`{"text":"do not include"}`))
	v, _ = limited.Result()
	if !limited.Full() || v.(map[string]any)["text"] != strings.Repeat("字", 16384)+"[truncated]" {
		t.Fatal("progress budget")
	}
}

func TestCallLogFilePositions(t *testing.T) {
	raw := []byte(`[
 {"file_id":"b","variable_name":"docs","variable_type":"array[file]","variable_index":1},
 {"file_id":"b","variable_name":"cover","variable_type":"file","variable_index":0},
 {"file_id":"a","variable_name":"docs","variable_type":"array[file]","variable_index":0},
 {"file_id":"a","variable_name":"invalid","variable_type":"file","variable_index":1}]`)
	files := OrderedCallFiles([]CallLogFile{{ID: "b"}, {ID: "unused"}, {ID: "a"}}, raw)
	if len(files) != 4 || files[0].ID != "a" || files[1].ID != "b" || files[2].Variable != "cover" || files[3].ID != "unused" || files[3].Kind != "" {
		t.Fatal(files)
	}
	for _, url := range []string{"https://a.test/doc?token=x", "https://a.test/docs#1", "http://a.test/x", "https://a:p@a.test/x", "https://a.test/hidden path", "https://a.test/[redacted]"} {
		if CallLogURL(url, true) != "" {
			t.Fatal(url)
		}
	}
	if CallLogURL("https://a.test/some/path", true) != "https://a.test" {
		t.Fatal("not origin-only")
	}
}

func TestCallLogUsage(t *testing.T) {
	empty := SummarizeCalls(nil)
	if empty.Tokens != nil || empty.Costs == nil {
		t.Fatal(empty)
	}
	calls := map[string]CallLogUsage{
		"1": {Execution: "dify:1"},
		"2": {Execution: "dify:1", Reported: true, Cost: "0.100000000000000001", Currency: "USD", Total: 2},
		"3": {Execution: "dify:2", Reported: true, Cost: "0.200000000000000002", Currency: "USD", Total: 3},
		"4": {Execution: "temporary:1", Reported: true, Cost: "1.250000000000000000", Currency: "CNY", Total: 5},
		"5": {Status: "stop_unconfirmed"},
		"6": {Status: "failed"},
		"7": {Execution: "dify:4", Status: "outcome_unknown"},
	}
	total := SummarizeCalls(calls)
	if total.Reported != 3 || total.Unknown != 1 || total.Unconfirmed != 1 || *total.Tokens != 10 || total.Costs["USD"] != "0.300000000000000003" || total.Costs["CNY"] != "1.250000000000000000" {
		t.Fatal(total)
	}
}

// spec: agent-v2-conversation-runtime/distinguish-a-wait-ending-from-execution-failure
// spec: agent-v2-conversation-runtime/explain-stopped-executions-in-history
func TestCallLogWaitAndStopMessages(t *testing.T) {
	deadline, ended, reason := "deadline_exceeded", "2026-02-01T01:00:00Z", "native_model_provider_timeout"
	for _, tc := range []struct{ lifecycle, want string }{
		{"running", ""},
		{"stopped", "Stopped because the execution deadline was reached."},
		{"stop_unconfirmed", "A stop was requested, but no confirmation was received."},
		{"outcome_unknown", "The execution outcome could not be confirmed."},
	} {
		s := CallLogStatus{Lifecycle: tc.lifecycle, WaitReason: &deadline, WaitEnded: &ended, StopReason: &deadline, StopRequested: &ended, Reason: &reason}
		status, failure := s.Messages()
		if failure != "" || status != tc.want {
			t.Errorf("%s: status=%q failure=%q", tc.lifecycle, status, failure)
		}
	}
}
