package domain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestAgentActivityReplay(t *testing.T) {
	type obj = engine.Fields
	p := NewAgentProcess("msg", "run", []Thought{{Message: "msg", Position: 9}, {Message: "foreign", Position: 99}})
	apply := func(kind string, index int, part obj, want int) Thought {
		t.Helper()
		data := obj{"event_kind": kind, "index": index, "part": part}
		if kind == "part_delta" {
			data["delta"] = part
		}
		rows, err := p.Apply(run.AgentEvent{Run: "run", Type: "pydantic_ai_event", Data: data})
		if err != nil || len(rows) != want {
			t.Fatal(rows, err)
		}
		if len(rows) == 0 {
			return Thought{}
		}
		return rows[0]
	}
	activity := func(v Thought) *ToolActivity {
		t.Helper()
		raw, _ := json.Marshal(v.Meta)
		a := Activity(string(raw))
		if a == nil {
			t.Fatal(v)
		}
		return a
	}
	think := apply("part_start", 0, obj{"part_kind": "thinking", "content": "起"}, 1)
	delta := apply("part_delta", 0, obj{"part_delta_kind": "thinking", "content_delta": "始"}, 1)
	if think.Position != 10 || think.ID != delta.ID || delta.Text != "起始" {
		t.Fatal(think, delta)
	}
	first := apply("part_delta", 1, obj{"part_delta_kind": "tool_call", "tool_call_id": " x ", "tool_name_delta": "lookup", "args_delta": `{"token":"private`}, 1)
	if first.Input != "" || activity(first).Status != "started" {
		t.Fatal(first)
	}
	more := apply("part_delta", 1, obj{"part_delta_kind": "tool_call", "args_delta": `","q":"a"}`}, 1)
	if first.ID != more.ID || strings.Contains(more.Input, "private") || !strings.Contains(more.Input, "REDACTED") {
		t.Fatal(more)
	}
	x := obj{"tool_call_id": " x ", "tool_name": "lookup", "args": obj{"q": "a"}}
	running := apply("function_tool_call", 1, x, 1)
	if a := activity(running); a.ID != "run: x " || a.Status != "running" || running.ID != first.ID {
		t.Fatal(a, running)
	}
	y := obj{"tool_call_id": "y", "tool_name": "lookup", "args": obj{"q": "b"}}
	other := apply("function_tool_call", 1, y, 1)
	if other.ID == running.ID {
		t.Fatal(other)
	}
	apply("function_tool_call", 1, y, 0)
	quota := obj{"tool_identity": "tool", "limit": 2, "used": 2, "execution_status": "not_executed", "reason": "call_limit_reached"}
	done := apply("function_tool_result", 1, obj{"tool_call_id": "y", "content": "no", "metadata": obj{"dify_tool_call_limit": quota}}, 1)
	if a := activity(done); a.Status != "not_executed" || a.Limit.Limit != 2 || done.ID != other.ID {
		t.Fatal(a, done)
	}
	p = NewAgentProcess("msg", "run", []Thought{running, done})
	apply("function_tool_call", 1, y, 0)
	apply("function_tool_result", 1, obj{"tool_call_id": "y", "content": "replayed"}, 0)
	apply("function_tool_call", 2, x, 0)
	returned := apply("function_tool_result", 0, obj{"tool_call_id": " x ", "part_kind": "tool-return", "content": "result"}, 1)
	if a := activity(returned); a.Status != "succeeded" || returned.ID != running.ID || returned.Observation != "result" {
		t.Fatal(a, returned)
	}
	apply("function_tool_call", 0, obj{"tool_name": "call_agent", "tool_call_id": "z", "args": "hidden"}, 0)
	apply("function_tool_result", 0, obj{"tool_call_id": "z", "content": "hidden"}, 0)
	last := apply("function_tool_call", 1, obj{"tool_name": "lookup", "tool_call_id": "pending"}, 1)
	if last.Position != 13 {
		t.Fatal(last)
	}
	digest := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	limits := run.AgentToolLimits{digest("tool"): {Identity: "tool", Limit: 5, Used: 1, Calls: map[string]int{digest("pending"): 1}}}
	final, err := p.Apply(run.AgentEvent{Type: "run_cancelled", Run: "run", ToolLimits: limits})
	if err != nil || len(final) != 1 || final[0].ID != last.ID {
		t.Fatal(err, final)
	}
	if a := activity(final[0]); a.Status != "cancelled" || a.Limit == nil || a.Limit.Status != "unconfirmed" {
		t.Fatal(a)
	}
	if _, err = p.Apply(run.AgentEvent{Type: "run_succeeded", Run: "other"}); err == nil {
		t.Fatal("mixed runs")
	}
}

func TestAgentProcessSegments(t *testing.T) {
	p := NewAgentProcess("m", "r", nil)
	a := p.Append("pro")
	b := p.Append("gress")
	if a.ID != b.ID || b.Answer != "progress" {
		t.Fatal(a, b)
	}
	if row, changed := p.Trim("gress!"); !changed || row.Answer != "pro" {
		t.Fatal(row)
	}
	if _, err := p.Apply(run.AgentEvent{Type: "pydantic_ai_event", Run: "r", Data: engine.Fields{"event_kind": "part_start", "part": engine.Fields{"part_kind": "thinking", "content": "thought"}}}); err != nil {
		t.Fatal(err)
	}
	if _, changed := p.Trim("progress"); changed {
		t.Fatal("trimmed earlier segment")
	}
	if c := p.Append("new"); c.ID == a.ID || c.Position != 3 {
		t.Fatal(c)
	}
}
