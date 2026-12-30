package fragment

import (
	"strings"
	"testing"
)

func TestCanvasPromptVisibility(t *testing.T) {
	r, err := DecodeRequest([]byte(sampleRequest))
	if err != nil {
		t.Fatal(err)
	}
	r.ApplyError = "editor diagnostic"
	r.Instruction = "now"
	model := Model{"p", "n"}
	for _, large := range []bool{false, true} {
		if large {
			r.Settings = Object{"text": strings.Repeat("文", 4200)}
			r.Nodes = nil
			r.FocusedID = "active"
			for i := range 12 {
				distance := Coordinate(i)
				r.Nodes = append(r.Nodes, Summary{ID: "visible", Kind: "llm", Distance: &distance})
			}
		}
		s, err := NewSession(r, EditorOptions{Model: model, Chat: large}, Resolver{})
		if err != nil {
			t.Fatal(err)
		}
		messages := s.InitialMessages(r, model)
		s.Close()
		if len(messages) != 5 || messages[2]["role"] != "assistant" || messages[3]["content"] != `{"instruction": "now"}` || messages[4]["content"] != `{"apply_error": "editor diagnostic"}` {
			t.Fatal("turns")
		}
		raw := jsonText(messages)
		for _, canary := range []string{"private code", "private secret", "private-key", "private value"} {
			if strings.Contains(raw, canary) {
				t.Fatal("private data in prompt")
			}
		}
		initial := text(messages[1]["content"])
		if large {
			if strings.Contains(initial, `"canvas"`) || strings.Count(initial, "visible") != 5 || !strings.Contains(initial, `"distance": 0.0`) || !strings.Contains(initial, "active") {
				t.Fatal(initial)
			}
		} else if !strings.Contains(initial, `"canvas"`) || !strings.Contains(initial, "你好 <&>") {
			t.Fatal(initial)
		}
	}
}

func TestCanvasInvocationControls(t *testing.T) {
	schema := Object{"parameter_rules": []any{Object{"name": "reasoning_effort", "options": arrayOf("low", "high")}}}
	if ReasoningParameters(schema, "high")["reasoning_effort"] != "high" || ReasoningParameters(schema, "medium")["reasoning_effort"] != "low" || len(ReasoningParameters(nil, "low")) != 0 {
		t.Fatal("model parameters")
	}
	if len(Tools(true)) != 19 || len(Tools(false)) != 6 || LookupTool("unknown") || !LookupTool("read_file") {
		t.Fatal("discovery tools")
	}
	for _, tool := range Tools(false) {
		if LookupTool(text(tool["name"])) {
			t.Fatal(tool["name"])
		}
	}
}
