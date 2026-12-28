package nodes

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type nativeCall struct {
	id, name, input, output, status, message string
	clippedInput, clippedOutput              bool
	start                                    time.Time
	elapsed                                  float64
	limit                                    *domain.ToolDisposition
}
type nativeActivity struct {
	in      engine.Invocation
	emit    engine.Emit
	labels  map[string]string
	icons   engine.Fields
	calls   map[string]*nativeCall
	order   []string
	clipped bool
}

func toolDisplay(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	clean := domain.AgentLogValue(v)
	s, ok := clean.(string)
	if !ok {
		data, _ := json.Marshal(clean)
		s = string(data)
	}
	const maxRunes = 16 << 10
	if utf8.RuneCountInString(s) > maxRunes {
		return string([]rune(s)[:maxRunes]), true
	}
	return s, false
}

func (c *nativeCall) active() bool { return c.status == "started" || c.status == "running" }

func (a *nativeActivity) handle(e domain.AgentEvent) error {
	kind, _ := e.Data["event_kind"].(string)
	if kind != "function_tool_call" && kind != "part_start" && kind != "function_tool_result" {
		return nil
	}
	part, _ := e.Data["part"].(engine.Fields)
	if part == nil && kind == "function_tool_result" {
		part, _ = e.Data["result"].(engine.Fields)
		if part == nil {
			part = e.Data
		}
	}
	id, _ := part["tool_call_id"].(string)
	name, _ := part["tool_name"].(string)
	typ, _ := part["part_kind"].(string)
	if id == "" || len(id) > 1024 || len(name) > 1024 {
		return nil
	}
	key := e.Run + ":" + id
	c := a.calls[key]
	if c != nil && !c.active() {
		return nil
	}
	if c == nil && name == "" {
		return nil
	}
	var status string
	switch {
	case kind == "part_start" && typ == "tool-call":
		if c != nil || !slices.Contains([]string{"shell_run", "shell_wait", "shell_input", "shell_interrupt"}, name) {
			return nil
		}
		status = "started"
	case kind == "function_tool_call" && typ == "tool-call" || kind == "part_start" && typ == "builtin-tool-call":
		if c != nil && c.status == "running" {
			return nil
		}
		status = "running"
	case kind == "function_tool_result" && (typ == "" || typ == "retry-prompt" || typ == "tool-return" || typ == "builtin-tool-return") || kind == "part_start" && typ == "builtin-tool-return":
		status = "succeeded"
	default:
		return nil
	}
	if c == nil {
		if len(a.order) >= 100 {
			a.clipped = true
			return nil
		}
		c = &nativeCall{id: id, name: name, start: time.Now()}
		if a.calls == nil {
			a.calls = map[string]*nativeCall{}
		}
		a.calls[key] = c
		a.order = append(a.order, key)
	}
	c.status = status
	if c.active() {
		c.input, c.clippedInput = toolDisplay(part["args"])
	} else {
		c.elapsed = time.Since(c.start).Round(time.Millisecond).Seconds()
		meta, _ := part["metadata"].(engine.Fields)
		c.limit = domain.ParseToolDisposition(meta["dify_tool_call_limit"])
		c.output, c.clippedOutput = toolDisplay(part["content"])
		switch {
		case typ == "retry-prompt" || part["outcome"] == "retried":
			c.status, c.message, c.output = "failed", c.output, ""
		case c.limit != nil && c.limit.Status == "not_executed":
			c.status = "not_executed"
			c.message = "Duplicate tool call. This request was not executed."
			if c.limit.Reason == "call_limit_reached" {
				c.message = fmt.Sprintf("Call limit reached (%d per run). This request was not executed.", c.limit.Limit)
			}
		case part["outcome"] == "failure" || meta["dify_tool_validation_failed"] == true || c.limit != nil && meta["dify_tool_execution_failed"] == true:
			c.status, c.message = "failed", c.output
		}
	}
	return a.send(key, c)
}

func (a *nativeActivity) entry(key string, c *nativeCall) engine.Fields {
	label := a.labels[c.name]
	if label == "" {
		label = c.name
	}
	metadata := engine.Fields{"agent_node_version": "2", "kind": "tool"}
	if !c.active() {
		metadata["elapsed_time"] = c.elapsed
	}
	if icon := a.icons[c.name]; icon != nil {
		metadata["icon"] = icon
	}
	data := engine.Fields{"tool_call_id": c.id, "tool_name": c.name, "tool_input": c.input, "tool_output": c.output, "node_title": a.in.Node.Title}
	if c.clippedInput {
		data["tool_input_truncated"] = true
	}
	if c.clippedOutput {
		data["tool_output_truncated"] = true
	}
	if c.limit != nil {
		data["call_limit"] = c.limit
	}
	return engine.Fields{"message_id": key, "label": label, "status": c.status, "error": optionalAgentString(c.message), "metadata": metadata, "data": data}
}

func (a *nativeActivity) send(key string, c *nativeCall) error {
	if a.emit == nil {
		return nil
	}
	entry := a.entry(key, c)
	delete(entry, "message_id")
	entry["id"], entry["node_id"], entry["node_execution_id"], entry["parent_id"] = key, a.in.Node.ID, a.in.ID, nil
	return a.emit(engine.Chunk{Selector: engine.Selector{a.in.Node.ID, "agent_log"}, AgentLog: entry})
}

func (a *nativeActivity) finish(log engine.Fields, attempt int, status, message string, limits domain.AgentToolLimits) error {
	saved, _ := log["action_logs"].([]engine.Fields)
	var first error
	for _, key := range a.order {
		c := a.calls[key]
		if c.active() {
			c.status = "failed"
			if status == "cancelled" {
				c.status = status
			}
			c.message, _ = toolDisplay(message)
			if c.message == "" && status != "cancelled" {
				c.message = "Tool call did not return a result."
			}
			c.limit = limits.Unconfirmed(c.id)
			c.elapsed = time.Since(c.start).Round(time.Millisecond).Seconds()
			if err := a.send(key, c); err != nil && first == nil {
				first = err
			}
		}
		entry := a.entry(key, c)
		entry["metadata"].(engine.Fields)["attempt"] = attempt
		if len(saved) >= 100 {
			a.clipped = true
			continue
		}
		saved = append(saved, entry)
	}
	saved, clipped := boundActions(saved, 256<<10)
	a.clipped = a.clipped || clipped
	if len(saved) > 0 {
		log["action_logs"] = saved
	} else {
		delete(log, "action_logs")
	}
	if a.clipped {
		log["action_logs_truncated"] = true
	}
	a.calls = nil
	a.order = nil
	return first
}
