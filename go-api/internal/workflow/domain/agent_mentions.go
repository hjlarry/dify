package domain

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

var agentReference = regexp.MustCompile(`\[\x{a7}agent:[^\x{a7}]*\x{a7}\]`)

func AgentMentionTokens(text string) []string {
	refs := agentReference.FindAllString(text, -1)
	return slices.DeleteFunc(refs, func(ref string) bool {
		label, ok := strings.CutSuffix(strings.TrimPrefix(ref, "[\u00a7agent:"), ":output\u00a7]")
		return ok && !strings.Contains(label, ":") && utf8.RuneCountInString(label) <= 255 && uuid.Validate(label) != nil
	})
}

// A reversed output marker has priority, except when an Agent with a UUID
// reference is literally named "output". Bare markers are output-only.
var promptMention = regexp.MustCompile(
	`\[\x{a7}([^:\x{a7}]+):([^:\x{a7}]*):output\x{a7}\]` +
		`|\[\x{a7}(skill|file|tool|cli_tool|knowledge|human|agent|node_output|output):([^:\x{a7}]+)(?::([^\x{a7}]*))?\x{a7}\]` +
		`|\x{a7}output:([^:\x{a7}]+)(?::([^\x{a7}]*))?\x{a7}`)
var residualMention = regexp.MustCompile(`\[\x{a7}[A-Za-z_][A-Za-z0-9_]*:[^\x{a7}]*\x{a7}\]`)

type PromptMention struct {
	Kind, ID, Label string
}

func decodeMention(parts []string) PromptMention {
	if parts[1] != "" {
		if parts[1] == "agent" && uuid.Validate(parts[2]) == nil {
			return PromptMention{"agent", parts[2], "output"}
		}
		return PromptMention{"output", parts[1], parts[2]}
	}
	if parts[3] != "" {
		return PromptMention{parts[3], parts[4], parts[5]}
	}
	return PromptMention{"output", parts[6], parts[7]}
}

func (m PromptMention) bounded() bool {
	return utf8.RuneCountInString(m.ID) <= 6144 && utf8.RuneCountInString(m.Label) <= 255
}
func (m PromptMention) AgentID() string {
	if id, err := uuid.Parse(m.ID); err == nil {
		return id.String()
	}
	return m.ID
}

func PromptMentions(prompt string) ([]PromptMention, []string) {
	var mentions []PromptMention
	var malformed []string
	parsed := map[string]bool{}
	for _, parts := range promptMention.FindAllStringSubmatch(prompt, -1) {
		m := decodeMention(parts)
		if m.bounded() {
			parsed[parts[0]] = true
			mentions = append(mentions, m)
		}
	}
	for _, raw := range residualMention.FindAllString(prompt, -1) {
		if !parsed[raw] {
			malformed = append(malformed, raw)
		}
	}
	return mentions, malformed
}

func mentionLabel(s string) string {
	if utf8.RuneCountInString(s) <= 255 {
		return s
	}
	return string([]rune(s)[:255])
}

func ExpandAgentPrompt(prompt string, resolve func(string, string) string) string {
	out := promptMention.ReplaceAllStringFunc(prompt, func(raw string) string {
		m := decodeMention(promptMention.FindStringSubmatch(raw))
		if m.bounded() && resolve != nil {
			id := m.ID
			if m.Kind == "agent" {
				id = m.AgentID()
			}
			if s := resolve(m.Kind, id); strings.TrimSpace(s) != "" {
				return s
			}
		}
		if m.Label != "" {
			return mentionLabel(m.Label)
		}
		return mentionLabel(m.ID)
	})
	return residualMention.ReplaceAllStringFunc(out, func(raw string) string {
		inner := strings.TrimSuffix(strings.TrimPrefix(raw, "[\u00a7"), "\u00a7]")
		parts := strings.SplitN(inner, ":", 3)
		for i := len(parts) - 1; i > 0; i-- {
			if value := strings.TrimSpace(parts[i]); value != "" {
				return mentionLabel(value)
			}
		}
		return mentionLabel(inner)
	})
}

func agentField(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func (s AgentSoul) ResolveMention(kind, id string) string {
	switch kind {
	case "human":
		contacts, _ := s.Human["contacts"].([]any)
		for _, raw := range contacts {
			contact, _ := raw.(map[string]any)
			if contact["id"] != id && contact["contact_id"] != id && contact["human_id"] != id {
				continue
			}
			who := agentField(contact, "name", "email")
			if who == "" {
				who = id
			}
			if channel := agentField(contact, "channel", "method", "contact_method"); channel != "" {
				return strings.ToUpper(channel) + " · " + who
			}
			return who
		}
	case "knowledge":
		for _, items := range [][]map[string]any{s.Knowledge.Spaces, s.Knowledge.Sets} {
			for _, item := range items {
				if item["id"] == id {
					return agentField(item, "name", "id")
				}
			}
		}
	case "cli_tool":
		for _, tool := range s.Tools.CLI {
			if tool["id"] == id || tool["name"] == id {
				return agentField(tool, "name", "id")
			}
		}
	case "tool":
		for _, tool := range s.Tools.Dify {
			name := agentField(tool, "tool_name")
			if name != "" && name == id {
				return agentField(tool, "name", "tool_name")
			}
			prefixes := []string{agentField(tool, "provider"), agentField(tool, "provider_id"), agentField(tool, "plugin_id")}
			if prefixes[2] != "" && prefixes[0] != "" {
				prefixes = append(prefixes, prefixes[2]+"/"+prefixes[0])
			}
			for _, p := range prefixes {
				if p == "" {
					continue
				}
				op, found := strings.CutPrefix(id, p+"/")
				if !found || op == "" || strings.Contains(op, "/") {
					continue
				}
				if name != "" && op == name {
					return agentField(tool, "name", "tool_name")
				}
				if name == "" {
					if op == "*" {
						return "all " + agentField(tool, "provider", "provider_id", "plugin_id") + " tools"
					}
					return op
				}
			}
		}
	}
	return ""
}

// ExpandOutputMentions leaves every other kind of mention untouched.
func ExpandOutputMentions(prompt string, outputs map[string]string) string {
	return promptMention.ReplaceAllStringFunc(prompt, func(raw string) string {
		m := decodeMention(promptMention.FindStringSubmatch(raw))
		if m.Kind != "output" || !m.bounded() {
			return raw
		}
		if s := outputs[m.ID]; s != "" {
			return s
		}
		if m.Label != "" {
			return m.Label
		}
		return m.ID
	})
}
