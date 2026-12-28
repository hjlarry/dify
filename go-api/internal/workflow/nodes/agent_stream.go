package nodes

import (
	"encoding/json"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type agentMessages struct {
	*toolStream
	invocation                string
	received, inside, content bool
	usage                     engine.Usage
	metadata                  engine.Fields
	logs                      []any
	positions                 map[string]int
}

func (s *agentMessages) accept(m provider.ToolMessage) error {
	s.received = true
	switch m.Type {
	case "log", "link":
		if err := s.closeThink(); err != nil {
			return err
		}
		if m.Type == "log" {
			if err := s.toolStream.accept(m); err != nil {
				return err
			}
			return s.log(m.Message)
		}
	case "text":
		text, ok := m.Message["text"].(string)
		if !ok {
			return provider.ErrProtocol
		}
		m.Message = engine.Fields{"text": s.repair(text)}
	case "json":
		data, _ := m.Message["json_object"].(engine.Fields)
		if meta, ok := data["execution_metadata"].(engine.Fields); ok {
			b, err := json.Marshal(meta)
			var usage engine.Usage
			if err != nil || json.Unmarshal(b, &usage) != nil || usage.Total < 0 || usage.Prompt < 0 || usage.Completion < 0 {
				return provider.ErrProtocol
			}
			s.usage = usage
			s.metadata = maps.Clone(meta)
			data = maps.Clone(data)
			delete(data, "execution_metadata")
			m.Message = engine.Fields{"json_object": data}
		}
	}
	return s.toolStream.accept(m)
}

func (s *agentMessages) log(m engine.Fields) error {
	id, _ := m["id"].(string)
	if id == "" {
		return provider.ErrProtocol
	}
	if s.positions == nil {
		s.positions = map[string]int{}
	}
	entry := engine.Fields{"id": id, "node_id": s.id}
	for _, key := range []string{"parent_id", "status", "label", "data", "metadata", "error"} {
		entry[key] = m[key]
	}
	if i, seen := s.positions[id]; seen {
		entry["parent_id"] = s.logs[i].(engine.Fields)["parent_id"]
		s.logs[i] = entry
	} else {
		s.positions[id] = len(s.logs)
		s.logs = append(s.logs, entry)
	}
	live := maps.Clone(entry)
	live["node_execution_id"] = s.invocation
	return s.emit(engine.Chunk{Selector: engine.Selector{s.id, "agent_log"}, AgentLog: live})
}

// Some historical strategies reopen a reasoning block while a tool is
// running. Keep their text and close the block before a log, link or EOF.
func (s *agentMessages) repair(text string) string {
	var b strings.Builder
	for text != "" {
		switch {
		case strings.HasPrefix(text, "<think>"):
			text = text[len("<think>"):]
			if s.inside {
				if !s.content {
					continue
				}
				b.WriteString("</think>")
			}
			b.WriteString("<think>")
			s.inside, s.content = true, false
		case strings.HasPrefix(text, "</think>"):
			text = text[len("</think>"):]
			b.WriteString("</think>")
			s.inside, s.content = false, false
		default:
			ch, n := utf8.DecodeRuneInString(text)
			if s.inside && !unicode.IsSpace(ch) {
				s.content = true
			}
			b.WriteString(text[:n])
			text = text[n:]
		}
	}
	return b.String()
}

func (s *agentMessages) closeThink() error {
	if !s.inside {
		return nil
	}
	s.inside, s.content = false, false
	return s.toolStream.accept(provider.ToolMessage{Type: "text", Message: engine.Fields{"text": "</think>"}})
}

func (s *agentMessages) finish(out engine.Result) (engine.Result, error) {
	if err := s.closeThink(); err != nil {
		return out, err
	}
	if len(s.json) == 0 {
		s.json = []any{engine.Fields{"data": []any{}}}
	}
	s.json = append(append([]any{}, s.logs...), s.json...)
	out, err := s.toolStream.finish(out)
	if err != nil {
		return out, err
	}
	out.Usage = s.usage
	usage := engine.Fields{"prompt_tokens": s.usage.Prompt, "completion_tokens": s.usage.Completion, "total_tokens": s.usage.Total}
	for _, k := range []string{"total_price", "currency", "prompt_price", "completion_price", "latency", "time_to_first_token", "time_to_generate"} {
		if val, ok := s.metadata[k]; ok {
			usage[k] = val
		}
	}
	for _, k := range []string{"total_tokens", "total_price", "currency", "tool_call_count", "elapsed_time"} {
		if val, ok := s.metadata[k]; ok {
			out.Metadata[k] = val
		}
	}
	out.Metadata["agent_log"] = append([]any{}, s.logs...)
	if _, provided := out.Outputs["usage"]; !provided {
		out.Outputs["usage"] = usage
		out.Order = append([]string{"text", "usage"}, out.Order[1:]...)
	}
	return out, nil
}
