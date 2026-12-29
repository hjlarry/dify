package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestNativeOutputDecisions(t *testing.T) {
	var j NativeJob
	if err := json.Unmarshal([]byte(`{"declared_outputs":[{"name":"score","type":"number","failure_strategy":{"retry":{"enabled":true,"max_retries":1},"on_failure":"default_value","default_value":0}},{"name":"tags","type":"array","array_item":{"type":"string"},"required":false,"failure_strategy":{"on_failure":"fail_branch"}},{"name":"summary","type":"string","required":false}],"output_routes":{"enabled":true,"routes":[{"id":"above","name":"x"},{"id":"below","name":"y"}]}}`), &j); err != nil {
		t.Fatal(err)
	}
	check := nativeCheck{}
	raw := engine.Fields{"score": true, "tags": []any{"ok", engine.Fields{"secret": "do-not-echo"}}, "switch": "above"}
	var out engine.Result
	log := engine.Fields{}
	retry, err := check.apply(t.Context(), j, raw, 0, log, &out)
	if err != nil || !strings.Contains(retry, "expected number, got bool") || !strings.Contains(retry, "items[1]") || strings.Contains(retry, "do-not-echo") || out.Outputs != nil {
		t.Fatal(retry, err, out)
	}
	var failure *engine.NodeError
	_, err = check.apply(t.Context(), j, raw, 1, log, &out)
	if !errors.As(err, &failure) || failure.Type != "output_type_check_failed_fail_branch" {
		t.Fatal(err)
	}
	delete(raw, "tags")
	if retry, err = check.apply(t.Context(), j, raw, 1, log, &out); err != nil || retry != "" || out.Handle != "above" || out.Outputs["score"] != float64(0) || raw["score"] != true {
		t.Fatal(retry, out, err)
	}
	raw["switch"] = "not-a-route"
	if _, err = check.apply(t.Context(), j, raw, 1, log, &out); !errors.As(err, &failure) || failure.Type != "output_route_selection_failed" {
		t.Fatal(err)
	}
}

func TestNativeFileAuthority(t *testing.T) {
	const ref = "dify-file-ref:eyJyZWNvcmRfaWQiOiIxIn0="
	file := engine.File{Reference: ref, Filename: "answer.pdf", TransferMethod: "tool_file", Type: "document"}
	var calls int
	check := nativeCheck{run: "r", session: domain.AgentSession{Agent: "one"}, resolve: func(_ context.Context, s domain.AgentSession, r string, p engine.Fields) (engine.File, error) {
		calls++
		if r != "r" || s.Agent != "one" || p["reference"] != ref {
			t.Fatal("authority")
		}
		return file, nil
	}}
	o := NativeOutput{Type: "file"}
	for _, v := range []any{ref, engine.Fields{"transfer_method": "local_file", "reference": "1"}, engine.Fields{"transfer_method": "tool_file", "reference": ref, "filename": "fake"}} {
		if _, why := check.validate(t.Context(), o, v); why == "" {
			t.Fatal(v)
		}
	}
	if calls != 0 {
		t.Fatal("accepted a raw id")
	}
	v := engine.Fields{"transfer_method": "tool_file", "reference": ref}
	if f, err := check.validate(t.Context(), o, v); err != "" || f != file || calls != 1 {
		t.Fatal(f, err)
	}
	a := NativeOutput{Type: "array", Item: &o}
	if files, err := check.validate(t.Context(), a, []any{v}); err != "" || files.([]any)[0] != file {
		t.Fatal(files, err)
	}
	if files, err := check.validate(t.Context(), a, []any{}); err != "" || files.(engine.Value).Kind() != engine.ArrayFile {
		t.Fatal(files, err)
	}
	check.resolve = nil
	if _, reason := check.validate(t.Context(), o, v); reason == "" {
		t.Fatal("unresolved file")
	}
}

func TestNativeOutputLegacyIDs(t *testing.T) {
	const allowed = "4bd6cc7e-e94d-498a-bd37-c9aa84d510d8"
	const denied = "4bd6cc7e-e94d-498a-bd37-c9aa84d510d9"
	check := nativeCheck{resolve: func(_ context.Context, _ domain.AgentSession, _ string, ref engine.Fields) (engine.File, error) {
		if ref["reference"] != engine.FileReference(allowed) {
			return engine.File{}, domain.ErrCallFileDenied
		}
		return engine.File{TransferMethod: "tool_file", Reference: engine.FileReference(allowed), Type: "document", Filename: "verified.pdf"}, nil
	}}
	bare, other := engine.Fields{"id": allowed}, engine.Fields{"id": denied}
	raw := engine.Fields{"one": bare, "many": []any{bare, bare}, "mixed": []any{bare, other}, "forged": engine.Fields{"id": allowed, "name": "fake"}, "nested": engine.Fields{"attachment": bare}, "untouched": []any{}}
	var out engine.Result
	_, err := check.apply(t.Context(), NativeJob{}, raw, 0, engine.Fields{}, &out)
	if err != nil || out.Outputs["one"].(engine.File).Filename != "verified.pdf" || out.Outputs["many"].([]any)[1].(engine.File).RelatedID() != allowed {
		t.Fatal(out, err)
	}
	for _, k := range []string{"mixed", "forged", "nested", "untouched"} {
		a, _ := json.Marshal(raw[k])
		b, _ := json.Marshal(out.Outputs[k])
		if string(a) != string(b) {
			t.Fatal(k, string(a), string(b))
		}
	}
	if _, err := check.validate(t.Context(), NativeOutput{Type: "file"}, bare); err == "" {
		t.Fatal("bare id bypassed declared file validation")
	}
	candidates := outputCandidates(engine.Fields{"report": []any{engine.Fields{"transfer_method": "tool_file", "reference": engine.FileReference(allowed)}}, "bad": engine.Fields{"id": denied, "extra": true}, "nested": engine.Fields{"nested": other}})
	if len(candidates) != 1 || !candidates[allowed] || !outputCandidates(engine.Fields{"v": bare})[allowed] {
		t.Fatal(candidates)
	}
}
