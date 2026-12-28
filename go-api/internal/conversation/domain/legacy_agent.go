package domain

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

// The original 1.21.1 English templates from core/agent/prompt/template.py.
//
//go:embed react-chat.txt
var reactChat string

//go:embed react-completion.txt
var reactCompletion string

type AgentTool struct {
	Enabled    bool
	Provider   string          `json:"provider_type"`
	ID         string          `json:"provider_id"`
	Name       string          `json:"tool_name"`
	Credential string          `json:"credential_id"`
	Parameters provider.Object `json:"tool_parameters"`
}

type AgentPlan struct {
	Function, Stream, Vision bool
	Mode, First, Instruction string
	Limit                    int
	Tools                    []AgentTool
}

type IterationError int

func (e IterationError) Error() string {
	return fmt.Sprintf("Agent exceeded the maximum iteration limit of %d. The agent was unable to complete the task within the allowed number of iterations.", int(e))
}

func (d Direct) AgentPlan(schema provider.Object, mode string) (AgentPlan, error) {
	var c struct {
		Enabled  bool
		Strategy string
		Max      int `json:"max_iteration"`
		Prompt   struct {
			First *string `json:"first_prompt"`
		}
		Tools []AgentTool
	}
	c.Max = 10
	if d.Mode != "agent-chat" || json.Unmarshal(d.Config.Agent, &c) != nil || !c.Enabled || c.Max < 0 || c.Strategy == "" || c.Strategy == "react_router" || c.Strategy == "router" {
		return AgentPlan{}, ErrConfig
	}
	var features []string
	raw, err := json.Marshal(schema["features"])
	if err != nil || json.Unmarshal(raw, &features) != nil {
		return AgentPlan{}, ErrConfig
	}
	has := func(feature string) bool { return slices.Contains(features, feature) }
	p := AgentPlan{Mode: mode, Limit: c.Max, Vision: has("vision"), Instruction: Prompt(d.Config.Instructions, d.Values)}
	p.Function = c.Strategy == "function_call" || has("tool-call") || has("multi-tool-call") || c.Strategy != "react" && c.Strategy != "cot" && d.Provider == "openai"
	p.Stream = !p.Function || has("stream-tool-call")
	for _, tool := range c.Tools {
		if !tool.Enabled {
			continue
		}
		if tool.ID == "" || tool.Name == "" || tool.Provider == "" || strings.Contains(tool.Name, ";") {
			return AgentPlan{}, ErrConfig
		}
		p.Tools = append(p.Tools, tool)
	}
	if !p.Function {
		p.First = reactChat
		if mode == "completion" {
			p.First = reactCompletion
		}
		if c.Prompt.First != nil {
			p.First = *c.Prompt.First
		}
	}
	return p, nil
}

// One final model turn is permitted after the tool budget is exhausted.
func (p AgentPlan) Rounds() int { return min(p.Limit, 99) + 1 }

func (a Action) JSON() string {
	data, _ := json.Marshal(a)
	return pyjson.Format(data, true)
}

func Scratchpad(thought, action, observation string) string {
	if thought == "" {
		thought = "I am thinking about how to help you"
	}
	s := "Thought: " + thought + "\n\n"
	if action != "" {
		s += "Action: " + action + "\n\n"
	}
	if observation != "" {
		s += "Observation: " + observation + "\n\n"
	}
	return s
}

func (p AgentPlan) History(thoughts []Thought, fallback string) []provider.Object {
	if len(thoughts) == 0 {
		if fallback == "" {
			return nil
		}
		thoughts = []Thought{{Text: fallback}}
	}
	if p.Function {
		var result []provider.Object
		for _, thought := range thoughts {
			result = append(result, thought.Prompts()...)
		}
		return result
	}
	// The old ReAct reader folds one user turn into one assistant scratchpad.
	text := "Final Answer: " + thoughts[0].Text
	for _, thought := range thoughts {
		calls := thought.Calls()
		if len(calls) == 0 {
			continue
		}
		raw, _ := json.Marshal(struct {
			Name  string          `json:"action"`
			Input json.RawMessage `json:"action_input"`
		}{calls[0].Name, calls[0].Input})
		text = Scratchpad(thoughts[0].Text, pyjson.Format(raw, true), *calls[len(calls)-1].Output)
	}
	return []provider.Object{{"role": "assistant", "content": text}}
}

func withoutUserMedia(messages []provider.Object) {
	for i, m := range messages {
		if m["role"] != "user" || m["name"] == "knowledge_retrieval" {
			continue
		}
		parts, ok := m["content"].([]any)
		if !ok {
			continue
		}
		var text []string
		for _, raw := range parts {
			block, _ := raw.(provider.Object)
			switch block["type"] {
			case "text":
				s, _ := block["data"].(string)
				text = append(text, s)
			case "image":
				text = append(text, "[image]")
			default:
				text = append(text, "[file]")
			}
		}
		messages[i] = maps.Clone(m)
		messages[i]["content"] = strings.Join(text, "\n")
	}
}

type AgentRound struct {
	Index                   int
	Query                   any
	Tools, History, Current []provider.Object
	Scratch                 string
}

func (p AgentPlan) Request(d Direct, r AgentRound) (provider.LLMRequest, error) {
	req := provider.LLMRequest{Stream: p.Stream, Parameters: maps.Clone(d.Parameters), Stop: slices.Clone(d.Stop), Tools: []provider.Object{}}
	if r.Index < 1 || r.Index > p.Rounds() {
		return req, ErrConfig
	}
	if r.Tools == nil || r.Index == p.Rounds() {
		r.Tools = []provider.Object{}
	}
	user := provider.Object{"role": "user", "content": r.Query}
	if p.Function {
		prompt, err := d.Compose(p.Mode, nil, nil)
		if err != nil {
			return req, err
		}
		for _, m := range prompt.Messages {
			if m["role"] == "system" {
				req.Messages = append(req.Messages, m)
			}
		}
		if len(req.Messages) == 0 && p.Instruction != "" {
			req.Messages = append(req.Messages, provider.Object{"role": "system", "content": p.Instruction})
		}
		req.Messages = append(req.Messages, r.History...)
		req.Messages = append(req.Messages, user)
		req.Messages = append(req.Messages, r.Current...)
		if len(r.Current) > 0 {
			withoutUserMedia(req.Messages)
		}
		req.Tools = r.Tools
		return req, nil
	}
	if d.Provider != "wenxin" && !slices.Contains(req.Stop, "Observation") {
		req.Stop = append(req.Stop, "Observation")
	}
	var names []string
	for _, t := range r.Tools {
		if name, ok := t["name"].(string); ok {
			names = append(names, name)
		}
	}
	raw, err := json.Marshal(r.Tools)
	if err != nil {
		return req, err
	}
	system := strings.ReplaceAll(p.First, "{{instruction}}", p.Instruction)
	system = strings.ReplaceAll(system, "{{tools}}", pyjson.Format(raw, true))
	system = strings.ReplaceAll(system, "{{tool_names}}", strings.Join(names, ", "))
	if p.Mode == "completion" {
		var history strings.Builder
		for _, m := range r.History {
			if m["role"] == "user" {
				history.WriteString("Question: ")
			}
			text, _ := m["content"].(string)
			history.WriteString(text + "\n\n")
		}
		system = strings.ReplaceAll(system, "{{historic_messages}}", history.String())
		system = strings.ReplaceAll(system, "{{agent_scratchpad}}", r.Scratch)
		user["content"] = strings.ReplaceAll(system, "{{query}}", "Question: "+d.Query)
		req.Messages = []provider.Object{user}
		return req, nil
	}
	req.Messages = []provider.Object{{"role": "system", "content": system}}
	req.Messages = append(req.Messages, r.History...)
	req.Messages = append(req.Messages, user)
	for _, m := range r.Current {
		_, blocks := m["content"].([]any)
		if m["role"] == "assistant" && (m["opaque_body"] != nil || blocks) {
			req.Messages = append(req.Messages, r.Current...)
			return req, nil
		}
	}
	if r.Scratch != "" {
		req.Messages = append(req.Messages, provider.Object{"role": "assistant", "content": r.Scratch}, provider.Object{"role": "user", "content": "continue"})
	}
	return req, nil
}
