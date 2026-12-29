package domain

import (
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

type Change struct {
	Op      string  `json:"operation"`
	Path    string  `json:"path"`
	Content *string `json:"content"`
	Mime    *string `json:"mime_type"`
}

type Plan struct {
	Reply       string   `json:"reply"`
	Suggestions []string `json:"suggestions"`
	Suggestion
	Operations []Change `json:"operations"`
}

var ErrPlan = &Failure{Status: 422, Code: "invalid_skill_assistant_response", Message: "the Skill Authoring assistant returned invalid file operations"}

func (c *Change) validate() error {
	name, err := Path(c.Path)
	if err != nil {
		return ErrPlan
	}
	root, _, _ := strings.Cut(name, "/")
	if name != Readme && root != "assets" && root != "references" && root != "scripts" {
		return ErrPlan
	}
	switch c.Op {
	case "delete":
		if name == Readme {
			return ErrPlan
		}
	case "mkdir":
	case "upsert_text":
		if c.Content == nil {
			return ErrPlan
		}
	default:
		return ErrPlan
	}
	c.Path = name
	return nil
}

func (c Change) Operation() Operation {
	op := Operation{Op: c.Op, Path: c.Path, Mime: c.Mime, Content: c.Content}
	if c.Op != "upsert_text" || c.Content == nil || c.Path == Readme || (!strings.HasSuffix(c.Path, ".md") && !strings.HasSuffix(c.Path, ".markdown")) {
		return op
	}
	h, err := parse(*c.Content)
	if err == nil && (value(h.root, "name") != nil || value(h.root, "description") != nil || value(h.root, "metadata") != nil) {
		text := strings.TrimLeft(h.body, "\r\n")
		op.Content = &text
	}
	return op
}

func FilterSuggestions(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		v := strings.ToLower(s)
		if s == "" || containsAny(v, "kebab", "display-name", "display name") ||
			containsAny(v, "review", "confirm", "choose", "finalize") && containsAny(v, "name", "名称", "名字", "命名") {
			continue
		}
		out = append(out, s)
		if len(out) == 3 {
			break
		}
	}
	return out
}

// Extract an object from a fenced response. Flow-style YAML accepts common
// model deviations such as single quotes and trailing commas. Revalidate the
// result as strict JSON, including every operation, before changing the draft.
func planObject(raw string) string {
	start, end := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}')
	if start < 0 || end < start {
		return ""
	}
	text := raw[start : end+1]
	if json.Valid([]byte(text)) {
		return text
	}
	var v map[string]any
	if yaml.Unmarshal([]byte(text), &v) != nil {
		return ""
	}
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(data)
}

func ParseSuggestions(raw string) []string {
	var list []string
	if json.Unmarshal([]byte(raw), &list) == nil {
		return FilterSuggestions(list)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(planObject(raw)), &fields) != nil {
		return nil
	}
	for _, key := range []string{"suggestions", "suggested_replies", "follow_up_suggestions", "quick_replies"} {
		var values []any
		if json.Unmarshal(fields[key], &values) != nil || len(values) == 0 {
			continue
		}
		var out []string
		for _, v := range values {
			if text, ok := v.(string); ok {
				out = append(out, text)
			}
		}
		return FilterSuggestions(out)
	}
	return nil
}

func (s Skill) keepIdentity(text string) (string, error) {
	h, err := parse(text)
	if err != nil {
		return "", err
	}
	put(h.root, "name", scalar(s.Name))
	body := strings.TrimLeft(h.body, "\r\n")
	if body != "" {
		body = "\n" + body
	}
	h.body = body
	return h.encode(s.Display)
}

func (s Skill) suggestIdentity(text string, suggestion Suggestion) (string, error) {
	if !strings.HasPrefix(s.Name, Placeholder+"-") || !suggestion.present() {
		return text, nil
	}
	name := optional(suggestion.Name)
	display := optional(suggestion.Display)
	if name == "" {
		name = generatedName(display, nil)
	}
	name, err := Name(name)
	if err != nil {
		return text, nil
	}
	s.Name, s.Display = name, DisplayName(name, display)
	if frontmatter.MatchString(text) {
		encoded, err := s.keepIdentity(text)
		if err == nil {
			return encoded, nil
		}
	}
	return s.Markdown(strings.TrimSpace(text))
}

func (s Skill) progressiveMarkdown(stage, current, candidate string) (string, error) {
	if !frontmatter.MatchString(candidate) {
		return current, nil
	}
	h, err := parse(candidate)
	if err != nil {
		return current, nil
	}
	if stage == "scenario" {
		description := str(h.root, "description")
		if description == "" {
			return current, nil
		}
		s.Description = truncate(description, 1024)
		return s.Markdown(EmptyDraft)
	}
	return s.keepIdentity(candidate)
}

func (a Assist) Plan(d Draft, raw string) (Plan, error) {
	var plan Plan
	dec := json.NewDecoder(strings.NewReader(planObject(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&plan) != nil || dec.Decode(new(any)) != io.EOF || utf8.RuneCountInString(plan.Reply) > 4000 ||
		len(plan.Suggestions) > 3 || len(plan.Operations) > 10 || !plan.Suggestion.valid() {
		return Plan{}, ErrPlan
	}
	for i := range plan.Operations {
		if err := plan.Operations[i].validate(); err != nil {
			return Plan{}, err
		}
	}
	for i := len(a.History) - 1; i >= 0; i-- {
		turn := a.History[i]
		if turn.Role != "assistant" || !turn.present() {
			continue
		}
		if optional(plan.Name) == "" {
			plan.Name = turn.Name
		}
		if optional(plan.Display) == "" {
			plan.Display = turn.Display
		}
		break
	}
	stage := a.Stage(d)
	if stage == "existing_skill" {
		return plan, nil
	}
	current, err := d.readme()
	if err != nil {
		current = EmptyDraft
	}
	changed := false
	var ops []Change
	for _, op := range plan.Operations {
		if op.Path != Readme {
			if stage == "resources" {
				ops = append(ops, op)
			}
			continue
		}
		if op.Op != "upsert_text" {
			continue
		}
		next, err := d.progressiveMarkdown(stage, current, *op.Content)
		if err != nil {
			return Plan{}, err
		}
		text, err := d.suggestIdentity(next, plan.Suggestion)
		if err != nil {
			return Plan{}, err
		}
		op.Content = &text
		changed = true
		ops = append(ops, op)
	}
	if !changed && plan.present() {
		text, err := d.suggestIdentity(current, plan.Suggestion)
		if err != nil {
			return Plan{}, err
		}
		mime := "text/markdown"
		ops = append(ops, Change{Op: "upsert_text", Path: Readme, Content: &text, Mime: &mime})
	}
	plan.Operations = ops
	return plan, nil
}
