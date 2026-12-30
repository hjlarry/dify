package fragment

import (
	"slices"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

// InitialMessages uses a typed public canvas. Requests may contain raw
// credentials in the private draft, which is never part of a model turn.
func (s *Session) InitialMessages(r Request, model Model) []Object {
	instructions := contracts().Instructions + "\nOptional guides: read only the relevant path directly.\n" + guideIndex
	if s.snapshot.chat {
		instructions += "\nChatflow: bind source=sys, output=query without a link. Reply with answer."
	} else {
		instructions += "\nWorkflow: sys.query is unavailable. Declare Start fields with input; return results via end."
	}
	if s.editor != nil {
		instructions += "\nTools edit a private draft. Inspect current nodes by alias or ID. /canvas.json is the original." +
			" validate_workflow checks current edits. Fix final_result issues using update, unlink, link or" +
			" replace_variable_reference on existing nodes; never repeat accepted edits."
	}
	type nearbyNode struct {
		ID       string      `json:"id,omitempty"`
		Title    string      `json:"title,omitempty"`
		Kind     string      `json:"type,omitempty"`
		Parent   string      `json:"parent,omitempty"`
		Distance *Coordinate `json:"distance"`
	}
	type prompt struct {
		Model       *Model        `json:"default_model,omitempty"`
		Canvas      *Canvas       `json:"canvas,omitempty"`
		Focused     string        `json:"focused_id,omitempty"`
		Nearby      *[]nearbyNode `json:"nearby,omitempty"`
		Instruction string        `json:"instruction"`
	}
	p := prompt{Model: &model}
	c := &s.snapshot.canvas
	if utf8.RuneCountInString(s.files["/canvas.json"]) <= 4096 {
		p.Canvas = c
	} else {
		p.Focused = c.FocusedID
		nearby := []nearbyNode{}
		for _, n := range c.Nodes {
			if n.Distance == nil {
				continue
			}
			nearby = append(nearby, nearbyNode{n.ID, n.Title, n.Kind, n.Parent, n.Distance})
			if len(nearby) == 5 {
				break
			}
		}
		p.Nearby = &nearby
	}
	messages := []Object{{"role": "system", "content": instructions}}
	for _, turn := range r.Previous {
		p.Instruction = turn.Instruction
		messages = append(messages, Object{"role": "user", "content": MessageText(p)}, Object{"role": "assistant", "content": MessageText(Object{"clarification": turn.Clarification})})
		p = prompt{}
	}
	p.Instruction = r.Instruction
	messages = append(messages, Object{"role": "user", "content": MessageText(p)})
	if r.ApplyError != "" {
		messages = append(messages, Object{"role": "user", "content": MessageText(Object{"apply_error": r.ApplyError})})
	}
	return messages
}

func MessageText(v any) string { return pyjson.Format([]byte(jsonText(v)), false) }

func ReasoningParameters(schema Object, effort string) Object {
	for _, rule := range provider.ToolObjects(schema["parameter_rules"]) {
		if rule["name"] != "reasoning_effort" {
			continue
		}
		options := pathParts(rule["options"])
		if slices.Contains(options, effort) {
			return Object{"reasoning_effort": effort}
		}
		if slices.Contains(options, "low") {
			return Object{"reasoning_effort": "low"}
		}
		break
	}
	return Object{}
}

func Tools(discovery bool) []Object {
	tools := []Object{}
	for _, t := range contracts().Tools {
		if discovery || EditTool(t.Name) || t.Name == "final_result" {
			tools = append(tools, Object{"name": t.Name, "description": t.Description, "parameters": t.Parameters})
		}
	}
	return tools
}

func LookupTool(name string) bool {
	for _, t := range contracts().Tools {
		if t.Name == name {
			return !EditTool(name) && name != "final_result"
		}
	}
	return false
}

func LookupGuidance() string { return contracts().LookupGuidance }
