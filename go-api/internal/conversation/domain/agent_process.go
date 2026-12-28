package domain

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type processStep struct {
	row      Thought
	callID   string
	activity *ToolActivity
	partial  strings.Builder
	finished bool
}

// AgentProcess tracks one backend run. Native call IDs are scoped by run,
// while part indexes may be reused by each subsequent model response.
type AgentProcess struct {
	message, runID string
	position       int
	calls          map[string]*processStep
	indexes        map[int]*processStep
	thinking       map[int]*processStep
	delegated      map[string]bool
	order          []*processStep
	answer         *processStep
	Labels         map[string]string
}

func NewAgentProcess(message, runID string, previous []Thought) *AgentProcess {
	p := &AgentProcess{message: message, runID: runID, calls: map[string]*processStep{}, indexes: map[int]*processStep{}, thinking: map[int]*processStep{}, delegated: map[string]bool{}}
	for _, row := range previous {
		if row.Message != message {
			continue
		}
		p.position = max(row.Position, p.position)
		raw, _ := json.Marshal(row.Meta)
		a := Activity(string(raw))
		if a == nil || a.Run != runID {
			continue
		}
		row.Meta = engine.Fields{"agent_v2_tool_activity": *a}
		step := &processStep{row: row, callID: a.Call, activity: a, finished: a.Status != "started" && a.Status != "running"}
		p.calls[a.Call] = step
		p.order = append(p.order, step)
	}
	return p
}

func (p *AgentProcess) newStep() *processStep {
	p.position++
	return &processStep{row: Thought{ID: uuid.NewString(), Message: p.message, Position: p.position}}
}

func processString(value any, preserve bool) string {
	text, _ := value.(string)
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || strings.EqualFold(trimmed, "none") || strings.EqualFold(trimmed, "null") || len(text) > 1024 || strings.ContainsRune(text, 0) {
		return ""
	}
	if preserve {
		return text
	}
	return trimmed
}

func processIndex(value any) int {
	var index int
	b, _ := json.Marshal(value)
	if value == nil || json.Unmarshal(b, &index) != nil || index < 0 {
		return -1
	}
	return index
}

func processDisplay(v any) string {
	text, _ := AgentText(run.AgentLogValue(v))
	return WithoutTransfers(strings.ReplaceAll(text, "\x00", ""))
}

func boundedError(text string) *string {
	if utf8.RuneCountInString(text) > 16<<10 {
		text = string([]rune(text)[:16<<10])
	}
	return &text
}

func (p *AgentProcess) Apply(e run.AgentEvent) ([]Thought, error) {
	if p.runID == "" || e.Run != p.runID {
		return nil, run.ErrAgentStream
	}
	if e.Terminal() {
		return p.finish(e)
	}
	if e.Type == "run_started" {
		return nil, nil
	}
	if e.Type != "pydantic_ai_event" {
		return nil, run.ErrAgentStream
	}
	data := e.Data
	index := processIndex(data["index"])
	part, _ := data["part"].(engine.Fields)
	var delta, result bool
	switch data["event_kind"] {
	case "part_delta":
		part, _ = data["delta"].(engine.Fields)
		switch part["part_delta_kind"] {
		case "thinking":
			return p.think(index, part["content_delta"]), nil
		case "tool_call":
			delta = true
		default:
			return nil, nil
		}
	case "part_start":
		switch part["part_kind"] {
		case "thinking":
			return p.think(index, part["content"]), nil
		case "tool-call", "builtin-tool-call":
		case "tool-return", "builtin-tool-return":
			result = true
		default:
			return nil, nil
		}
	case "function_tool_call", "output_tool_call":
	case "function_tool_result", "output_tool_result":
		result = true
		if part == nil {
			part, _ = data["result"].(engine.Fields)
		}
		if part == nil && data["content"] != nil {
			part = data
		}
	default:
		return nil, nil
	}
	if part == nil {
		return nil, nil
	}
	clear(p.thinking)
	p.answer = nil
	return p.tool(index, part, delta, result)
}

func (p *AgentProcess) think(index int, value any) []Thought {
	text, _ := value.(string)
	if text == "" {
		return nil
	}
	p.answer = nil
	step := p.thinking[index]
	if step == nil {
		step = p.newStep()
		p.thinking[index] = step
	}
	step.row.Text += processDisplay(text)
	return []Thought{step.row}
}

func (p *AgentProcess) Append(text string) Thought {
	clear(p.thinking)
	if p.answer == nil {
		p.answer = p.newStep()
	}
	p.answer.row.Answer += text
	return p.answer.row
}

// Trim returns the final process row only when the terminal answer changed it.
func (p *AgentProcess) Trim(answer string) (Thought, bool) {
	if p.answer == nil {
		return Thought{}, false
	}
	v := p.answer.row
	v.Answer = TrimAgentHistory(v.Answer, answer)
	return v, v.Answer != p.answer.row.Answer
}

func (p *AgentProcess) lookup(index int, id, name string, result bool) *processStep {
	if id != "" && p.calls[id] != nil {
		return p.calls[id]
	}
	if result {
		if id != "" || name == "" {
			return nil
		}
		var match *processStep
		for _, step := range p.order {
			if !step.finished && step.row.Tool == name {
				if match != nil {
					return nil
				}
				match = step
			}
		}
		return match
	}
	step := p.indexes[index]
	if step != nil && id != "" && step.callID != "" && step.callID != id {
		return nil
	}
	return step
}

func (p *AgentProcess) tool(index int, part engine.Fields, delta, result bool) ([]Thought, error) {
	id := processString(part["tool_call_id"], true)
	name := processString(part["tool_name"], false)
	if delta {
		name = processString(part["tool_name_delta"], false)
	}
	switch name {
	case "call_agent", "continue_agent_call", "query_agent_call", "wait_agent_call", "supplement_agent_call", "stop_agent_call":
		if id != "" {
			p.delegated[id] = true
		}
		return nil, nil
	}
	if p.delegated[id] {
		return nil, nil
	}
	step := p.lookup(index, id, name, result)
	if step != nil && step.finished {
		return nil, nil
	}
	if step == nil {
		if name == "" && id == "" {
			return nil, nil
		}
		step = p.newStep()
		p.order = append(p.order, step)
	}
	old := step.row
	if index >= 0 && !result {
		p.indexes[index] = step
	}
	if id != "" {
		step.callID = id
		p.calls[id] = step
	} else {
		id = step.callID
	}
	if step.activity != nil && step.activity.Status == "running" && delta {
		return nil, nil
	}
	if name == "" || result && step.row.Tool != "" {
		name = step.row.Tool
	}
	if name != "" {
		step.row.Tool = name
		label := p.Labels[name]
		if label == "" {
			label = name
		}
		step.row.Labels = engine.Fields{name: engine.Fields{"en_US": label, "zh_Hans": label}}
	}
	activity := ToolActivity{ID: p.runID + ":" + id, Run: p.runID, Call: id, Name: name, Status: "running"}
	switch {
	case result:
		step.finished = true
		step.row.Observation = processDisplay(part["content"])
		completeActivity(&activity, part, step.row.Observation)
	case delta:
		activity.Status = "started"
		value, err := AgentText(part["args_delta"])
		if err != nil || step.partial.Len()+len(value) > 4<<20 {
			return nil, run.ErrAgentStream
		}
		step.partial.WriteString(value)
		// A partial credential name cannot be reliably redacted.
		if strings.ContainsAny(value, "}]") && json.Valid([]byte(step.partial.String())) {
			step.row.Input = processDisplay(step.partial.String())
		}
	default:
		if part["args"] != nil {
			step.row.Input = processDisplay(part["args"])
		}
		step.partial.Reset()
	}
	if id != "" && name != "" {
		step.activity = &activity
		step.row.Meta = engine.Fields{"agent_v2_tool_activity": activity}
	}
	if reflect.DeepEqual(old, step.row) {
		return nil, nil
	}
	return []Thought{step.row}, nil
}

func completeActivity(a *ToolActivity, part engine.Fields, output string) {
	metadata, _ := part["metadata"].(engine.Fields)
	a.Limit = run.ParseToolDisposition(metadata["dify_tool_call_limit"])
	switch {
	case a.Limit != nil && a.Limit.Status == "not_executed":
		a.Status = "not_executed"
		note := "Duplicate tool call. This request was not executed."
		if a.Limit.Reason == "call_limit_reached" {
			note = fmt.Sprintf("Call limit reached (%d per run). This request was not executed.", a.Limit.Limit)
		}
		a.Error = &note
	case part["part_kind"] == "retry-prompt" || part["outcome"] == "failure" || part["outcome"] == "retried" || metadata["dify_tool_validation_failed"] == true || a.Limit != nil && metadata["dify_tool_execution_failed"] == true:
		a.Status = "failed"
		if output == "" {
			output = "Tool call failed."
		}
		a.Error = boundedError(output)
	default:
		a.Status = "succeeded"
	}
}

func (p *AgentProcess) finish(e run.AgentEvent) ([]Thought, error) {
	limits, err := run.AgentToolLimits(nil).Merge(e.ToolLimits)
	if err != nil {
		return nil, err
	}
	var rows []Thought
	for _, step := range p.order {
		if step.finished || step.activity == nil {
			continue
		}
		step.finished = true
		a := *step.activity
		a.Status = "failed"
		a.Error = boundedError("Tool call did not return a result.")
		if e.Type == "run_cancelled" {
			a.Status = "cancelled"
			a.Error = boundedError("Tool call was cancelled before its result returned.")
		}
		a.Limit = limits.Unconfirmed(a.Call)
		step.row.Meta = engine.Fields{"agent_v2_tool_activity": a}
		rows = append(rows, step.row)
	}
	return rows, nil
}
