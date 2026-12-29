package domain

import (
	"encoding/json"
	"strconv"
)

type AgentCopy struct {
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Role        *string `json:"role"`
	IconType    *string `json:"icon_type"`
	Icon        *string `json:"icon"`
	Background  *string `json:"icon_background"`
}

func (o AgentCopy) Resolve(raw string) (AgentMetadata, error) {
	var m AgentMetadata
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return m, err
	}
	if o.Name != "" {
		m.Name = o.Name
	}
	if o.Description != nil {
		m.Description = *o.Description
	}
	if o.Role != nil {
		m.Role = o.Role
	}
	if o.IconType != nil {
		m.IconType = o.IconType
	}
	if o.Icon != nil {
		m.Icon = o.Icon
	}
	if o.Background != nil {
		m.IconBackground = o.Background
	}
	return m, m.Validate()
}

// PostgreSQL varchar lengths count code points. Reserve space for the suffix
// before truncating, including when the source uses multi-byte characters.
func AgentCopyNames(base string, unix int64) []string {
	prefix := []rune(base)
	var names []string
	for i := 1; i <= 100; i++ {
		suffix := " copy"
		if i == 100 {
			suffix += " " + strconv.FormatInt(unix, 10)
		} else if i > 1 {
			suffix += " " + strconv.Itoa(i)
		}
		names = append(names, string(prefix[:min(len(prefix), 255-len(suffix))])+suffix)
	}
	return names
}
