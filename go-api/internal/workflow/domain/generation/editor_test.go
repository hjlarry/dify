package generation

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestEditorTemplates(t *testing.T) {
	task := "Read {{INPUT_TEXT}} and {{CODE_LANGUAGE}}"
	if !strings.Contains(OpenerPrompt(task, "variable"), task) || !strings.Contains(CodePrompt(task, "python"), task) {
		t.Fatal("expanded author input twice")
	}
	if CodePrompt("task", "python") == CodePrompt("task", "javascript") || RulePrompt(task, true) == RulePrompt(task, false) {
		t.Fatal("incorrect template selection")
	}
	if got := VariableNames(`[" os","name ","name","name"]`); !slices.Equal(got, []string{"os", "name ", "name", "name"}) {
		t.Fatal(got)
	}
	if v := VariableNames("no matches"); v == nil || len(v) != 0 {
		t.Fatal(v)
	}
}

func TestStructuredOutput(t *testing.T) {
	for raw, want := range map[string]string{
		`{"type":"object","properties":{"名字":"\u4e2d","a":"<ok>"}}`: "{\n  \"type\": \"object\",\n  \"properties\": {\n    \"名字\": \"中\",\n    \"a\": \"<ok>\"\n  }\n}",
		"~~~json\n{'z': 3, 'a': [true, null,],}\n~~~":               "{\n  \"z\": 3,\n  \"a\": [\n    true,\n    null\n  ]\n}",
		`[1, {"x": "a]"}]`: "[\n  1,\n  {\n    \"x\": \"a]\"\n  }\n]",
	} {
		if got, ok := StructuredOutput(raw); !ok || got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
	for _, raw := range []string{"false", "3", "null", "broken", "[&hello 'x', *hello]", `{foo: !custom bar}`} {
		if _, ok := StructuredOutput(raw); ok {
			t.Errorf("unexpected JSON %q", raw)
		}
	}
}

func TestInstructionRevision(t *testing.T) {
	r := Revision{Current: "使用 {{#error_message#}}", Instruction: "{{#current#}} {{#last_run#}} {{#error_message#}}", IdealOutput: "💡"}
	system, body, err := r.Prompts(PriorRun{NodeType: "code", ErrorMessage: "failed", Data: json.RawMessage(`{"inputs":{"x":"啊"},"status":"error"}`)})
	if err != nil || system != modifyCode || body != `{"current": "\u4f7f\u7528 {{#error_message#}}", "last_run": {"inputs": {"x": "\u554a"}, "status": "error"}, "instruction": "\u4f7f\u7528 failed {\"inputs\": {\"x\": \"\\u554a\"}, \"status\": \"error\"} failed", "ideal_output": "\ud83d\udca1"}` {
		t.Fatal(err, body)
	}
	system, body, err = r.Prompts(PriorRun{})
	if err != nil || system != modifyRule || !strings.Contains(body, `"last_run": null`) {
		t.Fatal(err, body)
	}
	out, ok := RevisionOutput("Done\n{'instruction': 'updated',}")
	if !ok || out["instruction"] != "updated" {
		t.Fatal(out)
	}
	if _, ok := RevisionOutput("no object"); ok {
		t.Fatal("missing object")
	}
}
