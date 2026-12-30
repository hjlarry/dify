package domain

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	ErrDaemon         = errors.New("plugin daemon unavailable")
	ErrMarketplace    = errors.New("marketplace unavailable")
	ErrProtocol       = errors.New("invalid plugin daemon response")
	ErrPluginIdentity = errors.New("invalid plugin identity")
	ErrValidation     = errors.New("provider credential validation failed")
)

type PluginError struct {
	Status int
	Code   int
	Kind   string
}

func (e *PluginError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("plugin daemon HTTP %d", e.Status)
	}
	return fmt.Sprintf("plugin daemon %s (code %d)", e.Kind, e.Code)
}

var component = regexp.MustCompile(`^[a-z0-9_-]+$`)

type ID struct{ Plugin, Name string }

func ParseID(raw string) (ID, error) {
	parts := strings.Split(raw, "/")
	for _, s := range parts {
		if len(s) > 255 || !component.MatchString(s) {
			return ID{}, ErrPluginIdentity
		}
	}
	switch len(parts) {
	case 1:
		return ID{"langgenius/" + raw, raw}, nil
	case 3:
		return ID{parts[0] + "/" + parts[1], parts[2]}, nil
	default:
		return ID{}, ErrPluginIdentity
	}
}

// ModelID resolves the historical Google model provider without changing
// generic plugin identities (for example, a tool also named google).
func ModelID(raw string) (ID, error) {
	id, err := ParseID(raw)
	if err == nil && id.Name == "google" && strings.HasPrefix(id.Plugin, "langgenius/") {
		id.Plugin = "langgenius/gemini"
	}
	return id, err
}

func ToolID(raw string) (ID, error) {
	id, err := ParseID(raw)
	if err == nil && strings.HasPrefix(id.Plugin, "langgenius/") {
		switch id.Name {
		case "jina", "siliconflow", "stepfun", "gitee_ai":
			id.Plugin = "langgenius/" + id.Name + "_tool"
		}
	}
	return id, err
}

func (id ID) String() string { return id.Plugin + "/" + id.Name }

func (id ID) Names() []string {
	names := []string{id.String()}
	if id.Plugin == "langgenius/"+id.Name {
		names = append(names, id.Name)
	}
	return names
}

func (id ID) Check(identifier string) error {
	if parsed, err := ParseID(id.String()); err != nil || parsed != id {
		return ErrPluginIdentity
	}
	if identifier != "" {
		base, version, ok := strings.Cut(identifier, ":")
		if !ok || base != id.Plugin || version == "" || strings.ContainsAny(version, "\r\n\t ") {
			return ErrPluginIdentity
		}
	}
	return nil
}

// Dispatch contains only a trusted, already resolved plugin identity. Its
// credentials must never be included in an event or console response.
type Dispatch struct {
	Tenant, User, App, Conversation, Message string
	ID                                       ID
	Identifier                               string
	Credentials                              Credentials `json:"-"`
	CredentialType                           string
	CredentialID                             string `json:"-"`
}

type Object = map[string]any
type Model struct {
	Dispatch
	Name, Type         string
	Cost               *Cost             `json:"-"`
	AppType, CreatedBy string            `json:"-"`
	Metering           map[string]string `json:"-"`
}
type LLMRequest struct {
	Model
	Messages   []Object
	Parameters Object
	Tools      []Object
	Stop       []string
	Stream     bool
}

// A model plugin may attach optional reasoning text to a result, its
// delta, or the assistant message. Some providers use non-text objects
// under the same keys. Ignore those without breaking the content stream.
type ReasoningFields struct {
	Content   any `json:"reasoning_content,omitempty"`
	Reasoning any `json:"reasoning,omitempty"`
	Camel     any `json:"reasoningContent,omitempty"`
}

func (v ReasoningFields) TextValue() string {
	for _, value := range []any{v.Content, v.Reasoning, v.Camel} {
		if s, ok := value.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

type Chunk struct {
	ReasoningFields
	Model       string `json:"model"`
	Fingerprint string `json:"system_fingerprint,omitempty"`
	Delta       struct {
		ReasoningFields
		Index        *int   `json:"index"`
		Message      Object `json:"message"`
		Usage        Object `json:"usage,omitempty"`
		FinishReason string `json:"finish_reason,omitempty"`
	} `json:"delta"`
	Structured Object `json:"structured_output,omitempty"`
}

func (c Chunk) ReasoningParts() []string {
	msg := c.Delta.Message
	values := ReasoningFields{Content: msg["reasoning_content"], Reasoning: msg["reasoning"], Camel: msg["reasoningContent"]}
	var out []string
	for _, v := range []ReasoningFields{c.ReasoningFields, c.Delta.ReasoningFields, values} {
		if text := v.TextValue(); text != "" {
			out = append(out, text)
		}
	}
	return out
}

func (c Chunk) Text() string {
	content := c.Delta.Message["content"]
	if s, ok := content.(string); ok {
		return s
	}
	var out strings.Builder
	parts, _ := content.([]any)
	for _, v := range parts {
		p, _ := v.(Object)
		if p["type"] == "text" {
			s, _ := p["data"].(string)
			out.WriteString(s)
		}
	}
	return out.String()
}

type ToolRequest struct {
	Dispatch
	Tool        string
	Parameters  Object
	Declaration Object `json:"-"`
}

type ToolMessage struct {
	Type    string `json:"type"`
	Message Object `json:"message"`
	Meta    Object `json:"meta,omitempty"`
}

type TriggerRequest struct {
	Dispatch
	RawHTTP                           []byte
	Event                             string
	Subscription, Payload, Parameters Object
}

type Invoker interface {
	InvokeLLM(context.Context, LLMRequest, func(Chunk) error) error
	InvokeTool(context.Context, ToolRequest, func(ToolMessage) error) error
	Trigger(context.Context, TriggerRequest) (Object, error)
}

type Validator interface {
	Validate(context.Context, Model) (Credentials, error)
	Schema(context.Context, Model) (Object, error)
}

func (e *PluginError) ClientSide() bool {
	if e.Status != 0 {
		return e.Status >= 400 && e.Status < 500
	}
	switch e.Kind {
	case "PluginDaemonBadRequestError", "PluginUniqueIdentifierError", "PluginNotFoundError", "PluginPermissionDeniedError":
		return true
	}
	return false
}
