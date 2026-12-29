package domain

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

var (
	frontmatter = regexp.MustCompile("(?s)^---\\r?\\n(.*?)\\r?\\n---(?:\\r?\\n)?")
	heading     = regexp.MustCompile("(?m)^#[\\t ]+(.+?)[\\t ]*$")
	yamlLine    = regexp.MustCompile("line ([0-9]+)")
)

type header struct {
	root   *yaml.Node
	body   string
	fields string
}

func fieldError(code, msg, key string, line int) *Failure {
	f := Fail(code, msg)
	f.Details["path"] = Readme
	if key != "" {
		f.Details["field"] = key
	}
	if line > 0 {
		f.Details["line"] = line
	}
	return f
}

func (h header) line(key string) int {
	for n, line := range strings.Split(h.fields, "\n") {
		if strings.HasPrefix(line, key) && strings.HasPrefix(strings.TrimLeft(line[len(key):], " \t"), ":") {
			return n + 2
		}
	}
	return 2
}

func parse(text string) (header, error) {
	h := header{root: &yaml.Node{Kind: yaml.MappingNode}, body: text}
	match := frontmatter.FindStringSubmatch(text)
	if match == nil {
		return h, nil
	}
	h.fields, h.body = match[1], text[len(match[0]):]
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(h.fields), &doc); err != nil {
		line := 0
		if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
			line, _ = strconv.Atoi(m[1])
			line++
		}
		return h, fieldError("invalid_skill_md", "SKILL.md frontmatter YAML is invalid: "+err.Error(), "", line)
	}
	if len(doc.Content) == 0 || doc.Content[0].Tag == "!!null" {
		return h, nil
	}
	h.root = doc.Content[0]
	if h.root.Kind != yaml.MappingNode {
		return h, Fail("invalid_skill_md", "SKILL.md frontmatter must be a mapping")
	}
	for i := 0; i < len(h.root.Content); i += 2 {
		if h.root.Content[i].Tag != "!!str" {
			return h, fieldError("invalid_skill_md", "SKILL.md frontmatter keys must be strings", "", 0)
		}
	}
	var v any
	if err := h.root.Decode(&v); err != nil {
		return h, fieldError("invalid_skill_md", "SKILL.md frontmatter YAML is invalid: "+err.Error(), "", 0)
	}
	return h, nil
}

func value(n *yaml.Node, key string) *yaml.Node {
	if n != nil && n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				return n.Content[i+1]
			}
		}
	}
	return nil
}

// The 1.21.1 reader uses PyYAML's YAML 1.1 boolean spellings.
func legacyBool(s string) bool {
	switch s {
	case "on", "On", "ON", "off", "Off", "OFF", "yes", "Yes", "YES", "no", "No", "NO":
		return true
	}
	return false
}
func scalar(s string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
	raw := yaml.Node{Kind: yaml.ScalarNode, Value: s}
	if s == "" || legacyBool(s) || raw.ShortTag() != "!!str" {
		n.Style = yaml.SingleQuotedStyle
	}
	return n
}
func put(n *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content[i+1] = v
			return
		}
	}
	n.Content = append(n.Content, scalar(key), v)
}

func str(n *yaml.Node, key string) string {
	v := value(n, key)
	if v == nil || v.Tag != "!!str" || v.Style == 0 && legacyBool(v.Value) {
		return ""
	}
	return strings.TrimSpace(v.Value)
}

func (h header) override() string {
	meta := value(h.root, "metadata")
	display := str(meta, "display-name")
	if display == "" {
		display = str(meta, "display_name")
	}
	return truncate(display, 128)
}

func (h header) draftDisplay() string {
	if display := h.override(); display != "" && display != Untitled {
		return display
	} else if display == "" && !strings.HasPrefix(str(h.root, "name"), Placeholder) {
		return ""
	}
	if m := heading.FindStringSubmatch(h.body); m != nil {
		if display := strings.TrimSpace(m[1]); display != Untitled {
			return truncate(display, 128)
		}
	}
	return ""
}

func (h header) encode(display string) (string, error) {
	meta := value(h.root, "metadata")
	if meta == nil || meta.Kind != yaml.MappingNode {
		meta = &yaml.Node{Kind: yaml.MappingNode}
		put(h.root, "metadata", meta)
	}
	put(meta, "display-name", scalar(display))
	var b bytes.Buffer
	b.WriteString("---\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(h.root); err != nil {
		return "", Fail("invalid_skill_md", fmt.Sprintf("SKILL.md frontmatter YAML is invalid: %v", err))
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	b.WriteString("---\n")
	b.WriteString(h.body)
	return b.String(), nil
}

func (s Skill) Markdown(body string) (string, error) {
	return s.render(body, nil)
}

// Archives contain the current skill identity and the author's custom metadata.
// Other draft-only frontmatter fields do not belong in the published package.
func (s Skill) archiveMarkdown(text string) (string, error) {
	h, err := parse(text)
	if err != nil {
		return "", err
	}
	return s.render(h.body, value(h.root, "metadata"))
}

func (s Skill) render(body string, meta *yaml.Node) (string, error) {
	h := header{root: &yaml.Node{Kind: yaml.MappingNode}, body: strings.TrimLeft(body, " \n\r\t")}
	put(h.root, "name", scalar(s.Name))
	put(h.root, "description", scalar(s.Description))
	if meta != nil && meta.Kind == yaml.MappingNode {
		put(h.root, "metadata", meta)
	}
	return h.encode(s.Display)
}

func (s Skill) WithDisplayName(text string) (string, error) {
	if !frontmatter.MatchString(text) {
		prefix, err := s.Markdown("")
		return prefix + text, err
	}
	h, err := parse(text)
	if err != nil {
		return "", err
	}
	return h.encode(s.Display)
}

// ResolveMetadata is strict on import and publication. An incomplete draft
// can be saved without committing its invalid fields to the skill record.
func (s *Skill) ResolveMetadata(text string) error {
	h, err := parse(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if err != nil {
		return err
	}
	return s.resolve(h)
}

func (s *Skill) resolve(h header) error {
	name := str(h.root, "name")
	if name == "" {
		return fieldError("missing_skill_name", "SKILL.md frontmatter name is required", "name", h.line("name"))
	}
	name, err := Name(name)
	if err != nil {
		return fieldError("invalid_skill_name", err.Error(), "name", h.line("name"))
	}
	desc := str(h.root, "description")
	if desc == "" {
		return fieldError("missing_skill_description", "SKILL.md frontmatter description is required", "description", h.line("description"))
	}
	if utf8.RuneCountInString(desc) > 1024 {
		return fieldError("invalid_skill_description", "skill description must be at most 1024 characters", "description", h.line("description"))
	}
	if s.Name != name {
		s.Manual = true
	}
	s.Name, s.Description = name, desc
	if display := h.draftDisplay(); display != "" {
		s.Display = display
	}
	return nil
}

// PreviewMarkdown reconciles legacy archive metadata with its published
// identity. Keep the actual download, other ZIP entries and matching text intact.
func (b Binding) PreviewMarkdown(text string) string {
	if !utf8.ValidString(text) || !frontmatter.MatchString(text) {
		return text
	}
	h, err := parse(text)
	if err != nil {
		return text
	}
	name := str(h.root, "name")
	if name == b.Name && str(h.root, "description") == b.Description && DisplayName(name, h.override()) == b.Display {
		return text
	}
	put(h.root, "name", scalar(b.Name))
	put(h.root, "description", scalar(b.Description))
	h.body = "\n" + strings.TrimLeft(h.body, "\n\r")
	result, err := h.encode(b.Display)
	if err != nil {
		return text
	}
	return result
}
