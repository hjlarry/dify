package domain

import "time"

// DraftValue is the private debugger value. Body carries the Graphon segment's
// JSON, which must never be returned directly when Kind is secret.
type DraftValue struct {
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
