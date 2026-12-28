package domain

import (
	"errors"
	"time"
)

var ErrDraftConflict = errors.New("draft variable changed during editing")
var ErrNoDraftValue = errors.New("draft variable not found")

// DraftValue is the private debugger value. Body carries the Graphon segment's
// JSON, which must never be returned directly when Kind is secret.
type DraftValue struct {
	Truncated                bool      `json:"-"`
	Size                     int64     `json:"-"`
	Length                   int32     `json:"-"`
	Node                     string    `json:"node"`
	Name                     string    `json:"name"`
	Description              string    `json:"description"`
	Kind                     string    `json:"kind"`
	Body                     string    `json:"body"`
	Visible                  bool      `json:"visible"`
	Editable                 bool      `json:"editable"`
	Execution                string    `json:"execution"`
	Initial                  bool      `json:"initial"`
	ID, Upload, OriginalKind string    `json:"-"`
	Created, Updated, Edited time.Time `json:"-"`
}
