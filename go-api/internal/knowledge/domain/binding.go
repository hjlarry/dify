package domain

import (
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/cases"
)

// SpaceBinding describes a user-facing alias for a Dify control space.
// The external space ID is only available from a current authorization grant.
type SpaceBinding struct {
	ID          string  `json:"id"`
	Control     string  `json:"control_space_id"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
}

func (b SpaceBinding) Same(other SpaceBinding) bool {
	if b.ID != other.ID || b.Name != other.Name || b.Control != other.Control {
		return false
	}
	if b.Description == nil || other.Description == nil {
		return b.Description == other.Description
	}
	return *b.Description == *other.Description
}

func validAlias(s string, limit int) bool {
	return s != "" && utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, func(r rune) bool { return r < 32 || r == 127 }) < 0
}
func (b *SpaceBinding) Normalize() bool {
	id, err := uuid.Parse(b.Control)
	if err != nil || len(b.Control) != 36 {
		return false
	}
	b.Control = id.String()
	b.ID, b.Name = strings.TrimSpace(b.ID), strings.TrimSpace(b.Name)
	return validAlias(b.ID, 255) && validAlias(b.Name, 120) && (b.Description == nil || utf8.RuneCountInString(*b.Description) <= 2000)
}

// IDs and CLI aliases share a namespace. Classic knowledge sets can be used
// alongside these bindings, with distinct IDs and names.
func AgentSpaces(spaces, sets []Object) ([]SpaceBinding, error) {
	if len(spaces) > 10 {
		return nil, ErrRetrieval
	}
	fold := cases.Fold().String
	ids, names, controls := map[string]bool{}, map[string]bool{}, map[string]bool{}
	out := make([]SpaceBinding, 0, len(spaces))
	for _, m := range spaces {
		if m["is_missing"] == true {
			return nil, ErrRetrieval
		}
		var b SpaceBinding
		b.ID, _ = m["id"].(string)
		b.Name, _ = m["name"].(string)
		b.Control, _ = m["control_space_id"].(string)
		if m["description"] != nil {
			s, ok := m["description"].(string)
			if !ok {
				return nil, ErrRetrieval
			}
			b.Description = &s
		}
		if !b.Normalize() {
			return nil, ErrRetrieval
		}
		id, name := fold(b.ID), fold(b.Name)
		if ids[id] || names[name] || controls[b.Control] || ids[name] || names[id] {
			return nil, ErrRetrieval
		}
		ids[id], names[name], controls[b.Control] = true, true, true
		out = append(out, b)
	}
	for _, s := range sets {
		id, _ := s["id"].(string)
		name, _ := s["name"].(string)
		if ids[fold(strings.TrimSpace(id))] || names[fold(strings.TrimSpace(name))] {
			return nil, ErrRetrieval
		}
	}
	return out, nil
}
