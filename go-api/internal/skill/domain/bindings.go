package domain

import (
	"encoding/json"
	"strings"
	"unicode"
)

func DisplayName(name, display string) string {
	if display != "" {
		return truncate(display, 128)
	}
	words := strings.Split(name, "-")
	for i, w := range words {
		if w != "" {
			r := []rune(strings.ToLower(w))
			r[0] = unicode.ToUpper(r[0])
			words[i] = string(r)
		}
	}
	return truncate(strings.Join(words, " "), 128)
}

type Binding struct {
	ID          string   `json:"id"`
	Priority    int      `json:"priority"`
	Name        string   `json:"name"`
	Display     string   `json:"display_name"`
	Icon        string   `json:"icon"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Status      string   `json:"status"`
	FileCount   int      `json:"file_count"`
	Published   *string  `json:"latest_published_version_id"`
	PublishedAt *int64   `json:"latest_published_at"`
	Updated     int64    `json:"updated_at"`
}

type Bindings struct {
	Agent string    `json:"agent_id"`
	IDs   []string  `json:"skill_ids"`
	Data  []Binding `json:"data"`
}

func (b *Binding) ReadManifest(raw string) bool {
	var m Manifest
	if json.Unmarshal([]byte(raw), &m) != nil || m.Name == "" {
		return false
	}
	b.Name, b.Display, b.Description = m.Name, DisplayName(m.Name, m.Display), m.Description
	return true
}

// Old releases may have no manifest identity. Resolve from the original
// SKILL.md when readable, retaining the current identity as a last resort.
func (b *Binding) ReadLegacy(data []byte, l Limits) {
	p, err := VersionFiles(data, l, Readme)
	if err != nil || len(p.Files) == 0 || p.Files[0].Content == nil {
		return
	}
	h, err := parse(*p.Files[0].Content)
	if err != nil {
		return
	}
	name := str(h.root, "name")
	if name == "" {
		return
	}
	b.Name, b.Display, b.Description = name, DisplayName(name, h.override()), str(h.root, "description")
}

func CheckBindings(ids []string) error {
	if len(ids) > 20 {
		return Fail("too_many_agent_skills", "agent skill binding limit exceeded")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return Fail("duplicate_skill_binding", "skill binding list contains duplicates")
		}
		seen[id] = true
	}
	return nil
}

type Reference struct {
	Type               string  `json:"type"`
	AgentID            string  `json:"agent_id"`
	Icon               *string `json:"agent_icon"`
	Background         *string `json:"agent_icon_background"`
	IconType           *string `json:"agent_icon_type"`
	Name               string  `json:"name"`
	Display            string  `json:"display_name"`
	AppID              *string `json:"app_id"`
	WorkflowID         *string `json:"workflow_id"`
	WorkflowName       *string `json:"workflow_name"`
	WorkflowIcon       *string `json:"workflow_icon"`
	WorkflowBackground *string `json:"workflow_icon_background"`
	WorkflowIconType   *string `json:"workflow_icon_type"`
	WorkflowVersion    *string `json:"workflow_version"`
	NodeID             *string `json:"node_id"`
	NodeName           *string `json:"node_name"`
}
