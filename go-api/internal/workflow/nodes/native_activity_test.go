package nodes

import (
	"encoding/json"
	"fmt"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"strings"
	"testing"
)

func TestNativeAgentActivity(t *testing.T) {
	var events []engine.Fields
	a := nativeActivity{in: engine.Invocation{ID: "exec", Node: engine.Node{ID: "n", Title: "Agent"}}, labels: map[string]string{"search": "Search"}, emit: func(c engine.Chunk) error { events = append(events, c.AgentLog); return nil }}
	send := func(kind, id, name, part string, extra engine.Fields) {
		extra["part_kind"], extra["tool_name"], extra["tool_call_id"] = part, name, id
		if err := a.handle(domain.AgentEvent{Run: "r", Data: engine.Fields{"event_kind": kind, "part": extra}}); err != nil {
			t.Fatal(err)
		}
	}
	send("part_start", "one", "search", "tool-call", engine.Fields{})
	for _, id := range []string{"one", "two", "one"} {
		send("function_tool_call", id, "search", "tool-call", engine.Fields{"args": engine.Fields{"API_KEY": "sensitive", "total_tokens": 9, "body": `{"password":"sensitive"}`}})
	}
	for range 2 {
		send("function_tool_result", "two", "search", "tool-return", engine.Fields{"content": "Bearer sensitive", "metadata": engine.Fields{"dify_tool_call_limit": engine.Fields{"tool_identity": "t", "used": 1, "limit": 1, "execution_status": "not_executed", "reason": "call_limit_reached"}}})
	}
	send("part_start", "three", "shell_run", "tool-call", engine.Fields{"args": "curl -u name:sensitive https://name:sensitive@host/a"})
	send("function_tool_result", "one", "", "tool-return", engine.Fields{"content": "success\nCookie: sensitive"})
	log := engine.Fields{}
	if err := a.finish(log, 1, "cancelled", "operation stopped", nil); err != nil {
		t.Fatal(err)
	}
	if len(events) != 6 || events[0]["status"] != "running" || events[2]["status"] != "not_executed" || events[3]["status"] != "started" || events[5]["status"] != "cancelled" {
		t.Fatal(events)
	}
	actions := log["action_logs"].([]engine.Fields)
	if len(actions) != 3 || actions[0]["message_id"] != "r:one" || actions[0]["label"] != "Search" || actions[0]["status"] != "succeeded" || actions[1]["message_id"] != "r:two" {
		t.Fatal(actions)
	}
	raw, _ := json.Marshal([]any{events, log})
	if strings.Contains(string(raw), "sensitive") || !strings.Contains(string(raw), `total_tokens\":9`) {
		t.Fatal(string(raw))
	}
}

func TestAgentActionHistoryBudget(t *testing.T) {
	log := engine.Fields{}
	var live string
	a := nativeActivity{emit: func(c engine.Chunk) error {
		if live == "" {
			live = c.AgentLog["data"].(engine.Fields)["tool_output"].(string)
		}
		return nil
	}}
	for attempt := range 2 {
		for i := range 56 {
			part := engine.Fields{"tool_name": "shell_run", "tool_call_id": fmt.Sprint(i), "content": "short"}
			if i < 5 {
				part["content"] = strings.Repeat("中🚀", 8600)
			}
			if attempt == 1 && i == 3 {
				part["outcome"], part["content"] = "failure", "error on retry"
			}
			if err := a.handle(domain.AgentEvent{Run: fmt.Sprint("run-", attempt), Data: engine.Fields{"event_kind": "function_tool_result", "result": part}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.finish(log, attempt, "succeeded", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	saved := log["action_logs"].([]engine.Fields)
	if len(saved) != 100 || actionBytes(saved) > 256<<10 || log["action_logs_truncated"] != true || saved[59]["error"] != "error on retry" || len([]rune(live)) != 16<<10 {
		t.Fatal(len(saved), actionBytes(saved), len(live))
	}
	if data := saved[1]["data"].(engine.Fields); data["tool_output"] != "" || data["tool_output_truncated"] != true {
		t.Fatal("clipped history retained a partial field")
	}
	if got, want := actionBytes(engine.Fields{"值": "a:b,🚀", "x": true}), len(`{"\u503c": "a:b,\ud83d\ude80", "x": true}`); got != want {
		t.Fatal(got, want)
	}
}
