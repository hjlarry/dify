package connection

import (
	"bytes"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/google/uuid"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

var (
	ErrRequired = errors.New("select a personal connection for every required tool")
	ErrPayload  = errors.New("invalid connection execution payload")
)

// Omitted and explicit null have different meanings on an existing Chatflow.
// Only omission restores choices saved on that conversation.
type RunInput struct {
	Revision    *string         `json:"connection_revision"`
	Connections json.RawMessage `json:"connections"`
}

func (in RunInput) Selection(conversation string) (SelectionInput, error) {
	out := SelectionInput{Conversation: conversation, Choices: Choices{}}
	if in.Revision != nil {
		id, err := uuid.Parse(*in.Revision)
		if err != nil {
			return out, ErrPayload
		}
		out.Revision = id.String()
	}
	if len(in.Connections) == 0 || bytes.Equal(bytes.TrimSpace(in.Connections), []byte("null")) {
		return out, nil
	}
	var values map[string]*string
	if json.Unmarshal(in.Connections, &values) != nil {
		return out, ErrPayload
	}
	for node, value := range values {
		if node == "" || utf8.RuneCountInString(node) > 255 {
			return out, ErrPayload
		}
		if value == nil {
			out.Choices[node] = ""
			continue
		}
		id, err := uuid.Parse(*value)
		if err != nil {
			return out, ErrPayload
		}
		out.Choices[node] = id.String()
	}
	return out, nil
}

type Binding struct {
	Node     string `json:"node_id"`
	Provider string `json:"provider"`
	ID       string `json:"connection_id"`
}

// Execution matches the 1.21.1 workflow_runs.connection_context. It only
// names a guest and selections. Each invocation rechecks them live.
type Execution struct {
	Guest
	Account    *string   `json:"account_id"`
	Workflow   string    `json:"workflow_id"`
	Revision   string    `json:"connection_revision"`
	Selections []Binding `json:"selections"`
}

func (e Execution) ValidFor(g Guest, workflow string) bool {
	if e.Guest != g || e.Account != nil || e.Workflow != workflow || len(e.Selections) == 0 {
		return false
	}
	for _, id := range []string{g.Tenant, g.App, g.User, workflow, e.Revision} {
		if uuid.Validate(id) != nil {
			return false
		}
	}
	seen := map[string]bool{}
	for _, row := range e.Selections {
		id, err := provider.ToolID(row.Provider)
		if row.Node == "" || utf8.RuneCountInString(row.Node) > 255 || seen[row.Node] || err != nil || id.String() != row.Provider || uuid.Validate(row.ID) != nil {
			return false
		}
		seen[row.Node] = true
	}
	return true
}

func (item PreflightStatus) Require(id string) error {
	if item.State == nil {
		return ErrCheckUnavailable
	}
	switch *item.State {
	case "disconnected":
		if id != "" {
			return ErrNotFound
		}
		return ErrRequired
	case "reconnect_required":
		return ErrReconnect
	case "invalid":
		return ErrCredentials
	case "connected":
		if item.ID == nil || *item.ID != id {
			return ErrConflict
		}
		return nil
	default:
		return ErrConflict
	}
}

func (p Preflight) Execution(g Guest, choices Choices) (*Execution, error) {
	out := &Execution{Guest: g, Workflow: p.Workflow, Revision: p.Revision}
	for _, item := range p.Connections {
		if err := item.Require(choices[item.Node]); err != nil {
			return nil, err
		}
		out.Selections = append(out.Selections, Binding{Node: item.Node, Provider: item.Provider, ID: *item.ID})
	}
	if !out.ValidFor(g, p.Workflow) {
		return nil, ErrConflict
	}
	return out, nil
}
