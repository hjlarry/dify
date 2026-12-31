package domain

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var (
	ErrConversation = errtext.New("Conversation Not Exists.")
	ErrRating       = errtext.New("A rating is required when there is no existing feedback to remove.")
	ErrCursor       = errtext.New("The conversation cursor is not in the current list. Refresh the list and try again.")
	ErrNoSource     = errtext.New("The conversation has no message from which to generate a name.")
	ErrCompleted    = errtext.New("Conversation has ended.")
	ErrMessage      = errtext.New("Message Not Exists.")
	ErrTask         = errtext.New("Task not found")
	ErrFirstMessage = errtext.New("First Message Not Exists.")
	ErrParent       = errtext.New("Parent message not found.")
	ErrChanged      = errtext.New("Conversation has changed. Try again.")
	ErrInvalid      = errtext.New("Invalid chat request.")
	ErrFile         = errtext.New("Invalid file.")
)

type Caller struct {
	run.Principal
	Mode, Origin, Session string
}

func (c Caller) Valid() bool {
	if !c.Principal.Valid() {
		return false
	}
	switch c.Mode {
	case "advanced-chat", "chat", "agent-chat", "agent":
	default:
		return false
	}
	switch c.Origin {
	case "web-app", "service-api":
		return c.Role == "end-user"
	case "debugger", "explore":
		return c.Role == "account"
	case "openapi":
		return c.Mode != "agent" || c.Role == "account"
	}
	return false
}

func (c Caller) Sender() (source, user, account string) {
	if c.Role == "account" {
		return "console", "", c.User
	}
	return "api", c.User, ""
}

type Conversation struct {
	ID, Mode, Name, Status, Introduction    string
	ModelConfig, Overrides, Binding, Origin string
	HasIntro                                bool
	Inputs                                  json.RawMessage
	Created, Updated                        time.Time
}

type Request struct {
	Caller
	Connections                                                connection.RunInput `json:"-"`
	AgentDraft                                                 AgentConfigTarget   `json:"-"`
	ExpectedGraph, ExpectedModelConfig, JobRun                 string
	Conversation, Parent, Query, Workflow, Trace, TraceSession string
	Inputs                                                     engine.Fields
	Files                                                      []engine.Fields
	AutoName                                                   bool
	Override                                                   json.RawMessage
}

// A turn contains the resolved, owner-scoped inputs used to admit a single
// message. Model selection and the original conversation's inputs may differ.
type Turn struct {
	Caller
	Connections                                           *connection.Execution `json:"-"`
	Trace                                                 string
	Conversation, Message, Task, Run, Parent, Query       string
	Fresh                                                 bool
	Preset                                                string
	Round                                                 int
	Created                                               time.Time
	Inputs                                                json.RawMessage
	Files                                                 []engine.File
	Defaults                                              []string
	ModelConfig, Provider, Model, Introduction, Overrides string
}

func (t Turn) Name() string {
	if t.Query == "" {
		return "New conversation"
	}
	r := []rune(t.Query)
	if len(r) > 20 {
		return string(r[:20]) + "…"
	}
	return t.Query
}

func NewTurn(r Request) (Turn, error) {
	if !r.Valid() || r.Query == "" {
		return Turn{}, ErrInvalid
	}
	parent := r.Parent
	if r.Origin == "service-api" || r.Origin == "openapi" {
		parent = uuid.Nil.String()
	}
	id := strings.TrimSpace(r.Conversation)
	if id != "" && uuid.Validate(id) != nil || parent != "" && uuid.Validate(parent) != nil {
		return Turn{}, ErrInvalid
	}
	return Turn{Caller: r.Caller, Trace: r.Trace, Conversation: id, Message: uuid.NewString(), Task: uuid.NewString(), Parent: parent,
		Query: strings.ReplaceAll(r.Query, "\x00", ""), Round: 1, Fresh: id == ""}, nil
}

// Extract user fields from the validated, frozen execution. The sys namespace
// is run-local and must never appear in messages.inputs or conversations.inputs.
func (t *Turn) BindExecution(e run.Execution) error {
	if e.Owner.Principal() != t.Principal || e.Owner.Conversation != t.Conversation || e.Message != t.Message || e.Owner.Mode != "advanced-chat" || e.Task != t.Task {
		return ErrChanged
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(e.Inputs, &fields) != nil || fields == nil {
		return ErrInvalid
	}
	if b, ok := fields["sys.files"]; ok && json.Unmarshal(b, &t.Files) != nil {
		return ErrFile
	}
	for key := range fields {
		if strings.HasPrefix(key, "sys.") {
			delete(fields, key)
		}
	}
	var features struct {
		Opening string `json:"opening_statement"`
	}
	if json.Unmarshal([]byte(e.Definition.Features), &features) == nil {
		t.Introduction = features.Opening
	}
	t.Overrides = e.Definition.Features
	t.Connections = e.Connections
	t.Defaults = e.DefaultUploads
	t.Run = e.Owner.Run
	var err error
	t.Inputs, err = json.Marshal(fields)
	return err
}
func (t Turn) Owner() run.RunOwner {
	return run.RunOwner{Tenant: t.Tenant, App: t.App, Role: t.Role, User: t.User, Run: t.Run, Mode: t.Mode, Conversation: t.Conversation}
}

// ToolExecution carries the message identity into standalone tool calls.
func (t Turn) ToolExecution() run.Execution {
	return run.Execution{Owner: t.Owner(), Message: t.Message, Task: t.Task, Origin: t.Origin, Session: t.Session}
}
