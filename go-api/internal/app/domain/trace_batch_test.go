package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// This digest and length were measured on the pinned 1.21.1 AgentTraceBatch
// model after inserting the omitted defaults. The nanoseconds exceed 2^53.
const runtimeBatch = `{"run_id":"11111111111111111111111111111111","invocation_id":"22222222222222222222222222222222","batch_id":"33333333333333333333333333333333","spans":[{"trace_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","span_id":"bbbbbbbbbbbbbbbb","name":"中文🔒 key token=abc","start_time_ns":1699999999999999998,"end_time_ns":1700000000000000001,"status":"error","attributes":{"Authorization":"foo","gen_ai.usage.input_tokens":3,"nested":["secret=key",null,1e-05,1e+21,0.0,"\n"]},"status_message":"token=dynamic","events":[{"name":"begin","timestamp_ns":3}]}]}`

func runtimeTrace(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	dec := json.NewDecoder(strings.NewReader(runtimeBatch))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTraceBatchDigest(t *testing.T) {
	b, err := ParseTraceBatch(runtimeTrace(t))
	if err != nil || b.Digest != "377037d8c4c80c831c99c9b8b8492a6a89fd61f3412e4c641598590ea135ca58" || b.Bytes != 623 || b.Final {
		t.Fatal(err, b.Digest, b.Bytes)
	}
	for _, content := range []bool{true, false} {
		spans := b.StoredSpans(content)
		data, err := json.Marshal(spans)
		if err != nil || strings.Contains(string(data), "foo") || strings.Contains(string(data), "dynamic") || strings.Contains(string(data), "token=abc") {
			t.Fatal("stored unmasked batch")
		}
		if (len(spans[0].Events) > 0) != content || spans[0].Attributes["gen_ai.usage.input_tokens"] != json.Number("3") {
			t.Fatal(spans)
		}
	}
	if b.Spans[0].Attributes["Authorization"] != "foo" {
		t.Fatal("changed original envelope")
	}
	state := TraceBatchState{TraceID: b.Spans[0].TraceID, State: "collecting"}
	if ok, err := state.Admit(b, 1, 623); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := state.Admit(b, 1, 622); err != TracePayloadLimit {
		t.Fatal(err)
	}
	state.TraceID = "different"
	if _, err := state.Admit(b, 1, 623); err != TraceIDMismatch {
		t.Fatal(err)
	}
	state.Final = true
	if _, err := state.Admit(b, 1, 623); err != TraceCollectionClosed {
		t.Fatal(err)
	}
	state.State = "accepted"
	state.PreviousInvocation, state.PreviousDigest = b.Invocation, b.Digest
	if ok, err := state.Admit(b, 1, 1); err != nil || ok {
		t.Fatal(ok, err)
	}
	state.PreviousInvocation = "different"
	if _, err := state.Admit(b, 1, 1); err != TraceBatchConflict {
		t.Fatal(err)
	}
}

func TestTraceBatchValidation(t *testing.T) {
	for k, v := range map[string]any{"extra": true, "name": nil, "span_id": "0000000000000000", "trace_id": "xx", "attributes": nil, "status": "unknown", "start_time_ns": "1.", "end_time_ns": -1, "events": []any{map[string]any{"name": "missing"}}} {
		body := runtimeTrace(t)
		body["spans"].([]any)[0].(map[string]any)[k] = v
		if _, err := ParseTraceBatch(body); err != InvalidTraceBatch {
			t.Fatal(k, err)
		}
	}
	body := runtimeTrace(t)
	item := body["spans"].([]any)[0].(map[string]any)
	item["start_time_ns"], item["name"], body["final"] = "1_000", `{"api-key":"no"}`, "on"
	b, err := ParseTraceBatch(body)
	if err != nil || !b.Final || b.Spans[0].Start != 1000 || b.StoredSpans(false)[0].Name.(map[string]any)["api-key"] != "[redacted]" {
		t.Fatal(err)
	}
}
