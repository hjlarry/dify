package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSkillAssistStages(t *testing.T) {
	d, err := NewDraft(Create{})
	if err != nil {
		t.Fatal(err)
	}
	a := Assist{Message: "Draft an invoice"}
	check := func(stage string) {
		t.Helper()
		if got := a.Stage(d); got != stage {
			t.Fatalf("stage %s want %s", got, stage)
		}
		if !strings.Contains(a.Prompt(d, ""), "<authoring_stage>"+stage+"</authoring_stage>") {
			t.Fatal(d)
		}
	}
	check("scenario")
	if !strings.Contains(a.Prompt(d, ""), "[empty draft; SKILL.md has no content yet]") {
		t.Fatal(d)
	}
	md := "---\nname: unwanted\ndescription: Build invoices\nmetadata:\n  display-name: Unwanted\n---\n# Body"
	ref := "---\nname: ref\n---\n\nRefer here"
	name, display := "write-invoices", "Write Invoices"
	a.History = []Turn{{Role: "assistant", Content: "What name?", Suggestion: Suggestion{Name: &name, Display: &display}}, {Role: "user", Content: "Use it"}}
	input, _ := json.Marshal(Plan{Reply: "Done", Operations: []Change{
		{Op: "upsert_text", Path: Readme, Content: &md}, {Op: "upsert_text", Path: "references/info.md", Content: &ref},
	}})
	plan, err := a.Plan(d, string(input))
	if err != nil || len(plan.Operations) != 1 || optional(plan.Name) != name {
		t.Fatal(plan, err)
	}
	next := *plan.Operations[0].Content
	if strings.Contains(next, "# Body") || !strings.Contains(next, EmptyDraft) || !strings.Contains(next, "name: write-invoices") {
		t.Fatal(next)
	}
	apply := func(text string) {
		t.Helper()
		content, err := d.SyncDraft(text)
		if err != nil || d.Manual || d.Name != name || d.Display != display {
			t.Fatal(d, err)
		}
		d.Files[0] = TextFile(Readme, "text/markdown", content)
	}
	apply(next)
	check("workflow")
	plan, err = a.Plan(d, string(input))
	if err != nil || len(plan.Operations) != 1 || !strings.Contains(*plan.Operations[0].Content, "# Body") {
		t.Fatal(plan, err)
	}
	apply(*plan.Operations[0].Content)
	check("resources")
	plan, err = a.Plan(d, string(input))
	if err != nil || len(plan.Operations) != 2 || *plan.Operations[1].Operation().Content != "Refer here" {
		t.Fatal(plan, err)
	}
	a.History = []Turn{{Role: "assistant", Content: "需要参考资源吗？"}, {Role: "user", Content: "不用了"}}
	check("finalize")
	a.History = nil
	d.Files = append(d.Files, TextFile("references/info.md", "text/markdown", "Refer here"))
	check("finalize")
	d.Manual = true
	check("existing_skill")
	plan, err = a.Plan(d, "Here is the plan:\n"+string(input))
	if err != nil || len(plan.Operations) != 2 || *plan.Operations[0].Content != md {
		t.Fatal(plan, err)
	}
}

func TestSkillAssistValidation(t *testing.T) {
	a := Assist{Message: "hi"}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Assist{{}, {Message: "ok", History: []Turn{{Role: "system", Content: "test"}}}, {Message: "ok", Attachments: make([]Attachment, 11)}, {Message: "ok", Model: &AssistModel{Model: "m"}}} {
		if bad.Validate() == nil {
			t.Fatal(bad)
		}
	}
	d, _ := NewDraft(Create{})
	for _, raw := range []string{
		`{"operation":"delete","path":"SKILL.md"}`,
		`{"operation":"upsert_text","path":"scripts/main.py"}`,
		`{"operation":"delete","path":"assets/../../x"}`,
		`{"operation":"mkdir","path":"scripts-other"}`,
		`{"operation":"rename","path":"references"}`,
		`{"operation":"mkdir","path":"assets","target_path":"scripts"}`,
	} {
		if _, err := a.Plan(d, `{"operations":[{"operation":"mkdir","path":"scripts"},`+raw+`]}`); !errors.Is(err, ErrPlan) {
			t.Fatal(raw, err)
		}
	}
	plan, err := a.Plan(d, `{'suggested_name': 'review-docs', 'reply': 'OK',}`)
	if err != nil || len(plan.Operations) != 1 || !strings.Contains(*plan.Operations[0].Content, "display-name: Review Docs") {
		t.Fatal(plan, err)
	}
	got := ParseSuggestions(`{"quick_replies":["  run test  ","confirm name"," choose display-name ","123","go","x"]}`)
	if strings.Join(got, ",") != "run test,123,go" {
		t.Fatal(got)
	}
	for i := range 20 {
		a.History = append(a.History, Turn{Role: "assistant", Content: fmt.Sprintf("turn-%02d", i)})
	}
	d.Files = append(d.Files, TextFile("references/c.md", "text/markdown", strings.Repeat("句", 60100)))
	text := a.Prompt(d, "abc")
	if strings.Contains(text, "turn-07") || !strings.Contains(text, "turn-08") || !strings.Contains(text, "[TRUNCATED]") || !strings.Contains(text, "<uploaded_context>\nabc") {
		t.Fatal(len(text))
	}
}
