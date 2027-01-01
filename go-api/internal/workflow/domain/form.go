package domain

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
)

var (
	ErrNoForm        = errors.New("human input form not found")
	ErrFormSurface   = errors.New("human input recipient cannot use this surface")
	ErrFormSubmitted = errors.New("human input form already submitted")
	ErrFormExpired   = errors.New("human input form expired")
	ErrFormData      = errors.New("invalid human input form data")
)

type FormDefinition struct {
	Content    string         `json:"form_content"`
	Inputs     []FormInput    `json:"inputs"`
	Actions    []FormAction   `json:"user_actions"`
	Rendered   string         `json:"rendered_content"`
	Expiration string         `json:"expiration_time"`
	Defaults   map[string]any `json:"default_values"`
	Title      string         `json:"node_title"`
	Display    bool           `json:"display_in_ui"`
}

type FormAction struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Style string `json:"button_style"`
}

type FormInput struct {
	Name       string       `json:"output_variable_name"`
	Type       string       `json:"type"`
	Default    *FormDefault `json:"default,omitempty"`
	Options    *FormOptions `json:"option_source,omitempty"`
	Types      []string     `json:"allowed_file_types,omitempty"`
	Extensions []string     `json:"allowed_file_extensions,omitempty"`
	Methods    []string     `json:"allowed_file_upload_methods,omitempty"`
	Limit      int          `json:"number_limits,omitempty"`
}

type FormDefault struct {
	Type     string   `json:"type"`
	Selector []string `json:"selector"`
	Value    string   `json:"value"`
}
type FormOptions struct {
	Type     string   `json:"type"`
	Selector []string `json:"selector"`
	Value    []string `json:"value"`
}

// Only expose fields of the relevant input variant, including the explicit
// null default and empty arrays expected by existing renderers.
func (f FormInput) MarshalJSON() ([]byte, error) {
	out := map[string]any{"type": f.Type, "output_variable_name": f.Name}
	switch f.Type {
	case "paragraph":
		out["default"] = f.Default
	case "select":
		out["option_source"] = f.Options
	case "file", "file-list":
		out["allowed_file_types"] = append([]string{}, f.Types...)
		out["allowed_file_extensions"] = append([]string{}, f.Extensions...)
		out["allowed_file_upload_methods"] = append([]string{}, f.Methods...)
		if f.Type == "file-list" {
			out["number_limits"] = f.Limit
		}
	default:
		return nil, ErrFormData
	}
	return json.Marshal(out)
}

type FormRecord struct {
	ID, Tenant, App, Run, Conversation, Node, Status, Action string
	Created, Expires                                         time.Time
	Definition                                               FormDefinition
	Data                                                     map[string]any
	Recipients                                               []Recipient `json:"-"`
}

type Recipient struct {
	ID, Kind string
	Payload  json.RawMessage `json:"-"`
	Token    string          `json:"-"`
}

type Delivery struct {
	ID, Config, Kind string
	Payload          json.RawMessage `json:"-"`
	Recipients       []Recipient     `json:"-"`
}

func (f FormRecord) Active(now time.Time, global time.Duration) error {
	if f.Status == "submitted" {
		return ErrFormSubmitted
	}
	if f.Status != "waiting" || !now.Before(f.Expires) || global > 0 && !now.Before(f.Created.Add(global)) {
		return ErrFormExpired
	}
	return nil
}

func (f FormRecord) Disposition(console bool) (string, []string) {
	token := ""
	channels := []string{}
	for _, r := range f.Recipients {
		var channel string
		switch r.Kind {
		case "console", "backstage":
			if console {
				if r.Token != "" && (token == "" || r.Kind == "backstage") {
					token = r.Token
				}
				continue
			}
			channel = "console"
		case "standalone_web_app":
			if !console {
				if token == "" {
					token = r.Token
				}
				continue
			}
			channel = "web_app"
		case "email_external", "email_member":
			channel = "email"
		case "instant_message":
			channel = "im"
		default:
			continue
		}
		if !slices.Contains(channels, channel) {
			channels = append(channels, channel)
		}
	}
	slices.Sort(channels)
	return token, channels
}

// A new form and its recipients become visible together with the pause.
// Re-pausing another branch keeps its original token and deadline.
type PendingForm struct {
	Record     FormRecord
	Deliveries []Delivery
}

const ExternalAgentWait = "dify.external_agent"

type ExternalWait struct {
	ID, Node, Title, Execution, Frame string
}

type Suspension struct {
	Waits []ExternalWait
	Pause Pause
	Forms []PendingForm
}
type Submission struct {
	Tenant, App, Run, Form, Recipient, Token, Action, Account, EndUser string
	Data                                                               map[string]any
}

// FormMail is a single leased delivery. Never include delivery credentials
// in workflow events or job payloads.
type FormMail struct {
	Recipient, Lease              string
	Token, Address, Subject, Body string `json:"-"`
}

type PauseDetails struct {
	At    time.Time
	Forms []PauseForm
}
type PauseForm struct{ ID, Node, Title, Token string }
