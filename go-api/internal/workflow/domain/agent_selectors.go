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
