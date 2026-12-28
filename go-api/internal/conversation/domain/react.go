package domain

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

type Action struct {
	Name  string          `json:"action_name"`
	Input json.RawMessage `json:"action_input"`
}

func (a Action) Final() bool {
	name := strings.ToLower(a.Name)
	return strings.Contains(name, "final") && strings.Contains(name, "answer")
}

func (a Action) Text() string {
	var plain string
	if json.Unmarshal(a.Input, &plain) == nil {
		return plain
	}
	return jsonText(a.Input, false)
}

// Keep Python's spaces and property order, including inside a malformed
// action which has to be shown as plain text. Never split quoted strings.
func jsonText(raw []byte, ascii bool) string {
	var buffer bytes.Buffer
	if json.Compact(&buffer, raw) != nil {
		return string(raw)
	}
	data := buffer.Bytes()
	var out strings.Builder
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case ':', ',':
			out.WriteByte(data[i])
			out.WriteByte(' ')
		case '"':
			start := i
			for i++; data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
				}
			}
			if ascii {
				var value string
				_ = json.Unmarshal(data[start:i+1], &value)
				pyjson.Quote(&out, value)
			} else {
				out.Write(data[start : i+1])
			}
		default:
			out.WriteByte(data[i])
		}
	}
	return out.String()
}

// The compatibility parser accepts one action per step. A fenced array
// uses its first item. Explicit name keys outrank arbitrary non-input keys.
func parseAction(raw string) *Action {
	if !json.Valid([]byte(raw)) {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	token, _ := dec.Token()
	if token == json.Delim('[') && dec.More() {
		token, _ = dec.Token()
	}
	if token != json.Delim('{') {
		return nil
	}
	names := map[string]json.RawMessage{}
	var name, input json.RawMessage
	for dec.More() {
		key, _ := dec.Token()
		k := strings.ToLower(key.(string))
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil
		}
		if strings.Contains(k, "input") {
			input = value
		} else {
			names[k] = value
			name = value
		}
	}
	for _, k := range []string{"action", "action_name", "tool", "tool_name", "name"} {
		if v, ok := names[k]; ok {
			name = v
			break
		}
	}
	a := &Action{Input: input}
	if len(name) == 0 || name[0] != '"' || json.Unmarshal(name, &a.Name) != nil || len(input) == 0 || input[0] != '{' && input[0] != '"' {
		return nil
	}
	return a
}

// ReactParser keeps a partial label, code fence or nested object between
// plugin deltas. Only ordinary text is eligible for immediate display.
type ReactParser struct {
	Action                 *Action
	label                  string
	last                   rune
	object                 strings.Builder
	depth, ticks           int
	quoted, escape, fenced bool
}

func (p *ReactParser) flush(out *strings.Builder) {
	source := p.object.String()
	p.object.Reset()
	raw := source
	if p.fenced {
		p.fenced = false
		raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "```"), "```"))
		if len(raw) >= 4 && strings.EqualFold(raw[:4], "json") {
			raw = strings.TrimSpace(raw[4:])
		}
	}
	if action := parseAction(raw); action != nil {
		p.Action = action
	} else if source == raw || json.Valid([]byte(raw)) && (strings.HasPrefix(raw, "[") || strings.HasPrefix(raw, "{")) {
		out.WriteString(jsonText([]byte(raw), false))
	} else {
		out.WriteString(source)
	}
	p.depth, p.ticks, p.quoted, p.escape = 0, 0, false, false
}

func (p *ReactParser) Feed(chunk string) string {
	var out strings.Builder
	for _, c := range chunk {
		prev := p.last
		p.last = c
		if p.fenced {
			p.object.WriteRune(c)
			if c == '`' {
				p.ticks++
			} else {
				p.ticks = 0
			}
			if p.ticks == 3 {
				p.flush(&out)
			}
			continue
		}
		if p.depth > 0 {
			p.object.WriteRune(c)
			switch {
			case p.escape:
				p.escape = false
			case p.quoted && c == '\\':
				p.escape = true
			case c == '"':
				p.quoted = !p.quoted
			case !p.quoted && c == '{':
				p.depth++
			case !p.quoted && c == '}':
				p.depth--
				if p.depth == 0 {
					p.flush(&out)
				}
			}
			continue
		}
		if p.label != "" || prev == 0 || prev == ' ' || prev == '\n' {
			candidate := p.label + string(c)
			lower := strings.ToLower(candidate)
			if lower == "thought:" || lower == "action:" {
				p.label = ""
				continue
			}
			if strings.HasPrefix("thought:", lower) || strings.HasPrefix("action:", lower) {
				p.label = candidate
				continue
			}
			out.WriteString(p.label)
			p.label = ""
		}
		if c == '`' {
			p.ticks++
			if p.ticks == 3 {
				p.fenced = true
				p.object.WriteString("```")
				p.ticks = 0
			}
			continue
		}
		if p.ticks > 0 {
			out.WriteString(strings.Repeat("`", p.ticks))
			p.ticks = 0
		}
		if c == '{' {
			p.depth = 1
			p.object.WriteRune(c)
		} else {
			out.WriteRune(c)
		}
	}
	return out.String()
}

func (p *ReactParser) Finish() string {
	s := p.object.String() + p.label
	if !p.fenced {
		s += strings.Repeat("`", p.ticks)
	}
	p.object.Reset()
	*p = ReactParser{Action: p.Action}
	return s
}
