// Package errtext holds complete messages whose spelling and punctuation
// are part of a Dify protocol, including workflow events and tool replies.
package errtext

import "fmt"

// Message preserves the original text. It does not imply that a caller
// is authorized to see it. Transports still choose which errors to disclose.
type Message struct{ text string }

func (m *Message) Error() string { return m.text }

// New keeps sentinel identity independent of the message text.
func New(text string) error { return &Message{text: text} }

// Errorf formats a complete message. Wrap internal causes with fmt.Errorf instead.
func Errorf(format string, args ...any) error { return New(fmt.Sprintf(format, args...)) }
