package domain

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const ErrCallFileDenied CallError = "permission_denied"

type CallFile struct {
	Reference string  `json:"reference"`
	Name      string  `json:"name"`
	Media     string  `json:"mime_type"`
	Size      int32   `json:"size"`
	Source    *string `json:"source_url"`
}

type FileSlot struct {
	Name  string `json:"variable_name"`
	Kind  string `json:"variable_type"`
	Index int    `json:"variable_index"`
}

func (v FileSlot) Valid() bool {
	return CallText(v.Name, 128) && utf8.ValidString(v.Name) && strings.IndexFunc(v.Name, func(r rune) bool { return r < 32 || r == 127 }) < 0 &&
		(v.Kind == "file" && v.Index == 0 || v.Kind == "array[file]" && v.Index >= 0 && v.Index <= 9999)
}

// Bind records named uses independently of delivery. A file may occupy
// several positions, but a position cannot change file on a retry.
func (v FileSlot) Bind(previous []byte, id string) ([]byte, error) {
	type entry struct {
		FileSlot
		File string `json:"file_id"`
	}
	var slots []entry
	if !v.Valid() || !CallUUID(id) || len(previous) > 0 && json.Unmarshal(previous, &slots) != nil {
		return nil, ErrCallFileDenied
	}
	for _, s := range slots {
		if s.Name != v.Name {
			continue
		}
		if s.Kind != v.Kind {
			return nil, CallError("file_variable_type_conflict")
		}
		if s.Index == v.Index {
			if s.File != id {
				return nil, CallError("file_position_conflict")
			}
			return nil, nil
		}
	}
	return json.Marshal(append(slots, entry{v, id}))
}
