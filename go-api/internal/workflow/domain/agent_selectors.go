package domain

import (
	"regexp"
	"strings"
)

var referencePattern = regexp.MustCompile(`\{\{#([^{}#]+\.[^{}#]+)#\}\}`)

// AgentSelectors extracts unique upstream references, preserving task order.
func AgentSelectors(prompt string) [][]string {
	seen := map[string]bool{}
	refs := [][]string{}
	for _, m := range referencePattern.FindAllStringSubmatch(prompt, -1) {
		parts := []string{}
		for _, s := range strings.Split(m[1], ".") {
			if s = strings.TrimSpace(s); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) < 2 {
			continue
		}
		switch parts[0] {
		case "sys", "env", "conversation", "rag", "current", "last_run", "error_message", "$output":
			continue
		}
		key := strings.Join(parts, ".")
		if seen[key] {
			continue
		}
		seen[key] = true
		refs = append(refs, parts)
	}
	return refs
}

// AgentTaskSegments preserves literal text, repeated selectors and the order
// of typed files. A variable's value is never interpreted as prompt syntax.
func AgentTaskSegments(prompt string, literal func(string), variable func([]string) error) error {
	cursor := 0
	for _, m := range referencePattern.FindAllStringSubmatchIndex(prompt, -1) {
		if m[0] > cursor {
			literal(prompt[cursor:m[0]])
		}
		path := strings.Split(prompt[m[2]:m[3]], ".")
		for i := range path {
			path[i] = strings.TrimSpace(path[i])
		}
		if err := variable(path); err != nil {
			return err
		}
		cursor = m[1]
	}
	if cursor < len(prompt) {
		literal(prompt[cursor:])
	}
	return nil
}
