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

type FileAuthority struct {
	Native     string `json:"run_id"`
	Capability string `json:"capability"`
	Call       string `json:"call_id"`
	Token      string `json:"dispatch_token"`
}

// CallFileOwner is derived from a verified capability, dispatch or ticket.
// A nested call acts as a producer for its own child context.
type CallFileOwner struct {
	Parent                 CallParent
	Native, Child, Context string
}

func (o CallFileOwner) Valid() bool {
	return o.Parent.Valid() && CallUUID(o.Native) && (o.Child == "" && o.Parent.Native == o.Native && o.Parent.Call == "" || CallUUID(o.Child) && CallUUID(o.Context))
}

type ReplyDelivery struct {
	Launch, Native, Message, ID, Name, Media, Key string
	Size                                          int32
}

type CallFileTicket struct {
	Parent  string `json:"parent_run_id"`
	Native  string `json:"run_id"`
	Child   string `json:"child_call_id,omitempty"`
	ID      string `json:"file_id"`
	Message string `json:"message_id,omitempty"`
	Local   bool   `json:"local_file"`
	Name    string `json:"name"`
	Media   string `json:"mime_type"`
	Max     int64  `json:"max_size"`
}

func NewFileTicket(o CallFileOwner, id string) CallFileTicket {
	return CallFileTicket{Parent: o.Parent.ID, Native: o.Native, Child: o.Child, ID: id}
}
